package handlers

import (
	"fmt"
	"net/http"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcpcatalog"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/tunnel"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

type catalogTunnelAssignmentRequest struct {
	TunnelName  string `json:"tunnelName"`
	ExpectedURL string `json:"expectedURL"`
}

type catalogTunnelAssignmentResponse struct {
	catalogTunnelAssignmentRequest
	CurrentURL string `json:"currentURL"`
	Valid      bool   `json:"valid"`
	Reason     string `json:"reason,omitempty"`
}

func resolveTunnelAssignmentEntry(req api.Context, catalog *v1.MCPCatalog) (*v1.MCPServerCatalogEntry, error) {
	if err := req.Get(catalog, req.PathValue("catalog_id")); err != nil {
		return nil, err
	}
	return mcpcatalog.ResolveSourceEntry(req.Context(), req.Storage, catalog, req.URL.Query().Get("sourceURL"), req.PathValue("entry_key"))
}

func (*MCPCatalogHandler) GetTunnelAssignment(req api.Context) error {
	// Authz lets auditors read everything under /api/mcp-catalogs/, but an assignment reveals private routing, so only
	// owners, administrators and read-only administrators, who share the admin read group, may read it. PUT and DELETE
	// are limited to owners and administrators by authz.
	if !req.UserCanReadAsAdmin() {
		return types.NewErrForbidden("catalog tunnel assignments require an administrator or read-only administrator")
	}

	var catalog v1.MCPCatalog
	entry, err := resolveTunnelAssignmentEntry(req, &catalog)
	if err != nil {
		return err
	}
	assignment := catalog.CurrentTunnelAssignment(entry)
	if assignment == nil {
		return types.NewErrNotFound("tunnel assignment not found")
	}
	response := catalogTunnelAssignmentResponse{
		TunnelName:  assignment.TunnelName,
		ExpectedURL: assignment.ExpectedURL,
		Valid:       true,
	}
	if entry.Spec.Manifest.RemoteConfig != nil {
		response.CurrentURL = entry.Spec.Manifest.RemoteConfig.FixedURL
	}
	// An assignment that is invalid is a fact to report. A check that could not be made says nothing about it, so
	// reporting it as invalid would mislead the automation that reads this.
	if _, err := mcpcatalog.ManifestWithTunnel(req.Context(), req.Storage, entry.Spec.Manifest, assignment.TunnelName, assignment.ExpectedURL); tunnel.IsInvalidReference(err) {
		response.Valid = false
		response.Reason = err.Error()
	} else if err != nil {
		return fmt.Errorf("check the tunnel assignment: %w", err)
	}
	return req.Write(response)
}

func (*MCPCatalogHandler) PutTunnelAssignment(req api.Context) error {
	var input catalogTunnelAssignmentRequest
	if err := req.Read(&input); err != nil {
		return types.NewErrBadRequest("invalid tunnel assignment: %v", err)
	}
	if input.TunnelName == "" || input.ExpectedURL == "" {
		return types.NewErrBadRequest("tunnelName and expectedURL are required")
	}
	var sourceRevision string
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var catalog v1.MCPCatalog
		entry, err := resolveTunnelAssignmentEntry(req, &catalog)
		if err != nil {
			return err
		}
		assignment := v1.CatalogEntryTunnelAssignment{
			SourceURL:   req.URL.Query().Get("sourceURL"),
			EntryKey:    req.PathValue("entry_key"),
			TunnelName:  input.TunnelName,
			ExpectedURL: input.ExpectedURL,
		}
		sourceRevision = catalog.TunnelSourceRevision(assignment.SourceURL)
		if _, err := mcpcatalog.ManifestWithTunnel(req.Context(), req.Storage, entry.Spec.Manifest, input.TunnelName, input.ExpectedURL); tunnel.IsInvalidReference(err) {
			return types.NewErrBadRequest("invalid tunnel assignment: %v", err)
		} else if err != nil {
			return fmt.Errorf("check the tunnel assignment: %w", err)
		}
		if current := catalog.CurrentTunnelAssignment(entry); current != nil && *current == assignment {
			return nil
		}
		entry.Spec.TunnelAssignment = &assignment
		if entry.Annotations == nil {
			entry.Annotations = make(map[string]string)
		}
		entry.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation] = sourceRevision
		// Storage admission checks the assignment again under the tunnel policy lock that tunnel updates and deletes
		// take, so the tunnel cannot be deleted, or narrowed past the URL, between the check above and this write.
		// Taking that lock here would deadlock admission.
		return req.Update(entry)
	}); err != nil {
		return err
	}
	// Also request a sync on an identical retry in case the preceding write
	// saved the assignment but failed to request reconciliation.
	if err := requestMCPCatalogSync(req, &sourceRevision); err != nil {
		return fmt.Errorf("failed to request sync for tunnel assignment: %w", err)
	}
	return req.Write(catalogTunnelAssignmentResponse{
		catalogTunnelAssignmentRequest: input,
		CurrentURL:                     input.ExpectedURL,
		Valid:                          true,
	})
}

func (*MCPCatalogHandler) DeleteTunnelAssignment(req api.Context) error {
	var foundEntry bool
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		foundEntry = false
		var catalog v1.MCPCatalog
		entry, err := resolveTunnelAssignmentEntry(req, &catalog)
		if err != nil {
			if httpErr, ok := err.(*types.ErrHTTP); ok && httpErr.Code == http.StatusNotFound || apierrors.IsNotFound(err) {
				return nil
			}
			return err
		}
		foundEntry = true
		// Until catalog sync moves an assignment after a rename, more than one object can hold an assignment for this
		// source and key, and while the move runs both hold it. Clearing only the resolved entry would leave another to
		// make it current again, so every object holding an assignment for this source and key is cleared, under the
		// lock the move also takes so the list cannot fall between the move's copy and its clear.
		sourceURL, entryKey := req.URL.Query().Get("sourceURL"), req.PathValue("entry_key")
		return withTunnelAssignmentLock(req, func() error {
			var entries v1.MCPServerCatalogEntryList
			if err := req.Storage.List(req.Context(), &entries, kclient.InNamespace(catalog.Namespace), kclient.MatchingFields{"spec.mcpCatalogName": catalog.Name}); err != nil {
				return err
			}
			for i := range entries.Items {
				stored := &entries.Items[i]
				assignment := stored.Spec.TunnelAssignment
				// Clear an assignment that is not current as well: nothing reads it, but it would become current again
				// if the source revision it was saved under ever matched again, such as after a source edit made outside
				// the API.
				if assignment == nil || stored.Name != entry.Name && (assignment.SourceURL != sourceURL || assignment.EntryKey != entryKey) {
					continue
				}
				stored.Spec.TunnelAssignment = nil
				delete(stored.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
				if err := req.Update(stored); err != nil {
					return err
				}
			}
			return nil
		})
	}); err != nil {
		return err
	}
	if foundEntry {
		if err := requestMCPCatalogSync(req, nil); err != nil {
			return fmt.Errorf("tunnel assignment cleared, but failed to request catalog sync: %w", err)
		}
	}
	req.WriteHeader(http.StatusNoContent)
	return nil
}

// withTunnelAssignmentLock runs fn under the lock that catalog sync takes while it moves an assignment to a renamed
// entry. Without a gateway there is no other writer to serialize with.
func withTunnelAssignmentLock(req api.Context, fn func() error) error {
	if req.GatewayClient == nil {
		return fn()
	}
	return req.GatewayClient.WithTunnelAssignmentLock(req.Context(), fn)
}
