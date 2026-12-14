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
// objects can match. The one holding the current assignment is resolved: after each sync, a current assignment is on
// the object Git defines, or stays on a superseded one only until sync can move it, so it is the object an
// administrator's change must reach. The newest object is not always that one: renaming an entry back during a partial
// sync moves the assignment to the older object. When no object, or more than one, holds a current assignment, the
// replacement is the one created last. Both hold one only for a moment while sync moves it, and the replacement then
// already has it. Objects created at the same time cannot be told apart, and are reported as ambiguous.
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
		match   *v1.MCPServerCatalogEntry
		tied    bool
		holders []*v1.MCPServerCatalogEntry
	)
	for i := range entries.Items {
		entry := &entries.Items[i]
		if !entry.IsGitManaged() || entry.Spec.SourceURL != sourceURL || entry.Spec.Manifest.EntryKey != entryKey {
			continue
		}
		// A stale assignment, such as one saved before the source was removed and added again, is not current, so it
		// cannot make an object win.
		if catalog.CurrentTunnelAssignment(entry) != nil {
			holders = append(holders, entry)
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
	if len(holders) == 1 {
		return holders[0], nil
	}
	if tied {
		return nil, types.NewErrAlreadyExists("synced catalog entry key is ambiguous")
	}
	return match, nil
}
