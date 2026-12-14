package operations

import (
	"context"
	"errors"
	"net/url"

	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

// MaxGroupSearchResults caps how many groups a search returns, so a broad query cannot page a whole directory.
const (
	MaxGroupSearchResults = 500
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

// SearchGroupsForAdmin returns up to MaxGroupSearchResults groups of the configured auth provider whose name matches
// query, and reports whether more remained. No auth provider yields no groups.
func SearchGroupsForAdmin(ctx context.Context, groups GroupDirectory, providers AuthProviderLocator, caller kuser.Info, query string) ([]types.Group, bool, error) {
	if err := RequireAdminRead(caller, "search groups"); err != nil {
		return nil, false, err
	}
	name, err := providers.GetConfiguredAuthProvider(ctx)
	if err != nil || name == "" {
		return nil, false, err
	}
	providerURL, err := providers.URLForAuthProvider(ctx, system.DefaultNamespace, name)
	if err != nil {
		return nil, false, err
	}
	// The gateway validates live groups against the provider's prefix, which a vMCP hop's context does not carry.
	prefix, err := providers.GroupIDPrefixForAuthProvider(ctx, system.DefaultNamespace, name)
	if err != nil {
		return nil, false, err
	}
	ctx = auth.ContextWithProviderGroupIDPrefix(ctx, prefix)

	var found []types.Group
	cursor := ""
	for {
		page, err := groups.ListAuthGroups(ctx, providerURL.String(), system.DefaultNamespace, name, client.ListAuthGroupsOptions{
			NameFilter: query,
			Limit:      client.MaxGroupPageSize,
			Cursor:     cursor,
		})
		if err != nil {
			return nil, false, err
		}
		if page.Reset {
			// The provider rejected the cursor and started over, so appending would duplicate groups.
			return nil, false, errors.New("the auth provider restarted the group listing; narrow the query and try again")
		}
		found = append(found, page.Groups...)
		if len(found) > MaxGroupSearchResults {
			return found[:MaxGroupSearchResults], true, nil
		}
		// An empty page or a repeated cursor means the provider is not advancing, so stop rather than loop forever.
		if page.NextCursor == "" || len(page.Groups) == 0 || page.NextCursor == cursor {
			return found, false, nil
		}
		if len(found) == MaxGroupSearchResults {
			// The page ended exactly at the cap, but the provider has more.
			return found, true, nil
		}
		cursor = page.NextCursor
	}
}
