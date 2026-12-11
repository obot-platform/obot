package mcpcatalog

import (
	"context"
	"net/url"
	"slices"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// ResolveSourceEntry resolves the entry object that Git currently defines for the source and key, which after a rename
// is the object that replaced the old one. Entry keys are scoped to the exact configured source, including its ref and
// path.
//
// A rename leaves the old object in place until a sync that parsed the whole source removes it, so for a while two
// objects can match. The replacement is the one created last. Objects created at the same time cannot be told apart,
// and are reported as ambiguous.
func ResolveSourceEntry(ctx context.Context, client kclient.Client, catalog *v1.MCPCatalog, sourceURL, entryKey string) (*v1.MCPServerCatalogEntry, error) {
	parsed, err := url.Parse(sourceURL)
	if err != nil || parsed.User != nil {
		return nil, types.NewErrBadRequest("sourceURL must be a valid source URL without embedded credentials")
	}
	if sourceURL == "" || entryKey == "" || !slices.Contains(catalog.Spec.SourceURLs, sourceURL) {
		return nil, types.NewErrNotFound("synced catalog entry not found")
	}

	var entries v1.MCPServerCatalogEntryList
	if err := client.List(ctx, &entries, kclient.InNamespace(catalog.Namespace), kclient.MatchingFields{"spec.mcpCatalogName": catalog.Name}); err != nil {
		return nil, err
	}
	var (
		match *v1.MCPServerCatalogEntry
		tied  bool
	)
	for i := range entries.Items {
		entry := &entries.Items[i]
		if !entry.IsGitManaged() || entry.Spec.SourceURL != sourceURL || entry.Spec.Manifest.EntryKey != entryKey {
			continue
		}
		switch {
		case match == nil || entry.CreationTimestamp.After(match.CreationTimestamp.Time):
			match, tied = entry, false
		case entry.CreationTimestamp.Equal(&match.CreationTimestamp):
			tied = true
		}
	}
	if match == nil {
		return nil, types.NewErrNotFound("synced catalog entry not found")
	}
	if tied {
		return nil, types.NewErrAlreadyExists("synced catalog entry key is ambiguous")
	}
	return match, nil
}
