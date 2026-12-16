package adminmcp

import (
	"context"
	"net/http"
	"net/url"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

// maxGroupSearchResults caps how many groups a search returns, so a broad query cannot page a whole directory.
const (
	maxGroupSearchResults = 500
)

// AuthProviderLocator resolves the configured auth provider from server state; *dispatcher.Dispatcher satisfies it.
type AuthProviderLocator interface {
	GetConfiguredAuthProvider(ctx context.Context) (string, error)
	URLForAuthProvider(ctx context.Context, namespace, name string) (url.URL, error)
	GroupIDPrefixForAuthProvider(ctx context.Context, namespace, name string) (string, error)
}

// GroupDirectory is the part of the gateway client that lists auth provider groups.
type GroupDirectory interface {
	ListAuthGroups(ctx context.Context, authProviderURL, authProviderNamespace, authProviderName string, opts client.ListAuthGroupsOptions) (client.ListAuthGroupsResult, error)
}

// groupSearch is one search of the configured auth provider's groups.
type groupSearch struct {
	Groups []types.Group
	// Truncated reports that more groups matched than maxGroupSearchResults.
	Truncated bool
	// Degraded reports that the provider could not be listed, so Groups holds only groups seen at past sign-ins.
	Degraded bool
}

// findGroups returns up to maxGroupSearchResults groups of the configured auth provider whose name matches
// query. No auth provider yields no groups.
func findGroups(ctx context.Context, groups GroupDirectory, providers AuthProviderLocator, caller kuser.Info, query string) (groupSearch, error) {
	var search groupSearch
	if err := operations.RequireAdminRead(caller, "search groups"); err != nil {
		return search, err
	}
	name, err := providers.GetConfiguredAuthProvider(ctx)
	if err != nil || name == "" {
		return search, err
	}
	providerURL, err := providers.URLForAuthProvider(ctx, system.DefaultNamespace, name)
	if err != nil {
		return search, err
	}
	// The gateway validates live groups against the provider's prefix, which a vMCP hop's context does not carry.
	prefix, err := providers.GroupIDPrefixForAuthProvider(ctx, system.DefaultNamespace, name)
	if err != nil {
		return search, err
	}
	ctx = auth.ContextWithProviderGroupIDPrefix(ctx, prefix)

	cursor := ""
	for {
		page, err := groups.ListAuthGroups(ctx, providerURL.String(), system.DefaultNamespace, name, client.ListAuthGroupsOptions{
			NameFilter: query,
			Limit:      client.MaxGroupPageSize,
			Cursor:     cursor,
		})
		if err != nil {
			return groupSearch{}, err
		}
		if page.Reset && page.Degraded {
			// The provider failed after the first page and the gateway restarted from its cache, which cannot use the
			// provider's cursor. Keep what the provider returned; the cache's first page would overlap it.
			search.Degraded, search.Truncated = true, true
			return search, nil
		}
		if page.Reset {
			// The provider rejected its own cursor and started over, so appending would duplicate groups.
			return groupSearch{}, types2.NewErrHTTP(http.StatusConflict, "the auth provider restarted the group listing; narrow the query and try again")
		}
		search.Degraded = search.Degraded || page.Degraded
		search.Groups = append(search.Groups, page.Groups...)
		if len(search.Groups) > maxGroupSearchResults {
			search.Groups, search.Truncated = search.Groups[:maxGroupSearchResults], true
			return search, nil
		}
		if page.Degraded && page.NextCursor != "" {
			// Each later page would wait out the failing provider again before reading the cache, so stop here.
			search.Truncated = true
			return search, nil
		}
		// An empty page or a repeated cursor means the provider is not advancing, so stop rather than loop forever. A
		// remaining cursor means the provider still reports more, so the result is incomplete.
		if page.NextCursor == "" || len(page.Groups) == 0 || page.NextCursor == cursor {
			search.Truncated = page.NextCursor != ""
			return search, nil
		}
		if len(search.Groups) == maxGroupSearchResults {
			// The page ended exactly at the cap, but the provider has more.
			search.Truncated = true
			return search, nil
		}
		cursor = page.NextCursor
	}
}
