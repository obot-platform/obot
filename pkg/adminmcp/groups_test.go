package adminmcp

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/auth"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

type pagedProviders struct {
	name string
	err  error
}

// pagedGroups serves pages pages of perPage groups each, with a cursor on every page but the last. emptyFrom, when set,
// makes that page and later ones empty but still carry a cursor; sameCursor makes every cursor identical; resetFrom,
// when set, reports that page as a restart from the first page; degradedFrom marks that page and later ones as
// cache fallbacks.
type pagedGroups struct {
	pages        int
	perPage      int
	emptyFrom    int
	resetFrom    int
	degradedFrom int
	sameCursor   bool
	filters      []string
	namespace    string
	name         string
	prefix       string
}

func (f pagedProviders) GetConfiguredAuthProvider(context.Context) (string, error) {
	return f.name, f.err
}

func (pagedProviders) URLForAuthProvider(context.Context, string, string) (url.URL, error) {
	return url.URL{Scheme: "http", Host: "provider"}, nil
}

func (pagedProviders) GroupIDPrefixForAuthProvider(context.Context, string, string) (string, error) {
	return "test/", nil
}

func (f *pagedGroups) ListAuthGroups(ctx context.Context, _, namespace, name string, opts gclient.ListAuthGroupsOptions) (gclient.ListAuthGroupsResult, error) {
	f.filters = append(f.filters, opts.NameFilter)
	f.namespace, f.name = namespace, name
	f.prefix = auth.ProviderGroupIDPrefixFromContext(ctx)
	page := len(f.filters)
	result := gclient.ListAuthGroupsResult{
		Reset:    f.resetFrom > 0 && page >= f.resetFrom,
		Degraded: f.degradedFrom > 0 && page >= f.degradedFrom,
	}
	for i := range f.perPage {
		if f.emptyFrom > 0 && page >= f.emptyFrom {
			break
		}
		id := strconv.Itoa(page*1000 + i)
		result.Groups = append(result.Groups, gatewaytypes.Group{ID: id, Name: "g" + id})
	}
	if page < f.pages {
		result.NextCursor = "cursor" + strconv.Itoa(page)
		if f.sameCursor {
			result.NextCursor = "same"
		}
	}
	return result, nil
}

func TestFindGroups(t *testing.T) {
	admin := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}
	basic := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleBasic.Groups()}}

	for _, test := range []struct {
		name          string
		caller        kuser.Info
		providers     pagedProviders
		groups        *pagedGroups
		wantCount     int
		wantTruncated bool
		wantDegraded  bool
		wantCalls     int
		wantErr       string
	}{
		{
			name:      "no provider",
			caller:    admin,
			providers: pagedProviders{},
			groups:    &pagedGroups{pages: 1, perPage: 2},
			wantCalls: 0,
		},
		{
			name:      "single page",
			caller:    admin,
			providers: pagedProviders{name: "github-auth-provider"},
			groups:    &pagedGroups{pages: 1, perPage: 2},
			wantCount: 2,
			wantCalls: 1,
		},
		{
			name:          "paged past the cap",
			caller:        admin,
			providers:     pagedProviders{name: "github-auth-provider"},
			groups:        &pagedGroups{pages: 10, perPage: gclient.MaxGroupPageSize},
			wantCount:     maxGroupSearchResults,
			wantTruncated: true,
			wantCalls:     5,
		},
		{
			name:      "exactly the cap without a cursor",
			caller:    admin,
			providers: pagedProviders{name: "github-auth-provider"},
			groups:    &pagedGroups{pages: 5, perPage: gclient.MaxGroupPageSize},
			wantCount: maxGroupSearchResults,
			wantCalls: 5,
		},
		{
			name:          "exactly the cap with a cursor",
			caller:        admin,
			providers:     pagedProviders{name: "github-auth-provider"},
			groups:        &pagedGroups{pages: 6, perPage: gclient.MaxGroupPageSize},
			wantCount:     maxGroupSearchResults,
			wantTruncated: true,
			wantCalls:     5,
		},
		{
			name:          "empty page with a cursor",
			caller:        admin,
			providers:     pagedProviders{name: "github-auth-provider"},
			groups:        &pagedGroups{pages: 10, perPage: 2, emptyFrom: 2},
			wantTruncated: true,
			wantCount:     2,
			wantCalls:     2,
		},
		{
			name:          "repeated cursor",
			caller:        admin,
			providers:     pagedProviders{name: "github-auth-provider"},
			groups:        &pagedGroups{pages: 10, perPage: 2, sameCursor: true},
			wantTruncated: true,
			wantCount:     4,
			wantCalls:     2,
		},
		{
			// As the gateway does when the provider fails after page 1: the cache cannot use the provider's cursor, so it
			// restarts (Reset) and is a fallback (Degraded).
			name:          "provider fails after the first page",
			caller:        admin,
			providers:     pagedProviders{name: "github-auth-provider"},
			groups:        &pagedGroups{pages: 3, perPage: 2, degradedFrom: 2, resetFrom: 2},
			wantCount:     2,
			wantTruncated: true,
			wantDegraded:  true,
			wantCalls:     2,
		},
		{
			name:          "degraded page stops paging",
			caller:        admin,
			providers:     pagedProviders{name: "github-auth-provider"},
			groups:        &pagedGroups{pages: 10, perPage: 2, degradedFrom: 1},
			wantCount:     2,
			wantTruncated: true,
			wantDegraded:  true,
			wantCalls:     1,
		},
		{
			name:      "provider restarts the listing",
			caller:    admin,
			providers: pagedProviders{name: "github-auth-provider"},
			groups:    &pagedGroups{pages: 10, perPage: 2, resetFrom: 2},
			wantErr:   "the auth provider restarted the group listing",
		},
		{
			name:      "basic caller",
			caller:    basic,
			providers: pagedProviders{name: "github-auth-provider"},
			groups:    &pagedGroups{pages: 1, perPage: 2},
			wantErr:   "administrative read access is required to search groups",
		},
		{
			name:      "provider error",
			caller:    admin,
			providers: pagedProviders{err: errors.New("boom")},
			groups:    &pagedGroups{pages: 1, perPage: 2},
			wantErr:   "boom",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := findGroups(t.Context(), test.groups, test.providers, test.caller, "eng")
			if test.wantErr != "" {
				require.ErrorContains(t, err, test.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, got.Groups, test.wantCount)
			require.Equal(t, test.wantTruncated, got.Truncated)
			require.Equal(t, test.wantDegraded, got.Degraded)
			require.Len(t, test.groups.filters, test.wantCalls)
			for _, f := range test.groups.filters {
				require.Equal(t, "eng", f)
			}
			if test.wantCalls > 0 {
				require.Equal(t, system.DefaultNamespace, test.groups.namespace)
				require.Equal(t, test.providers.name, test.groups.name)
				// Without the provider's prefix in the context, the gateway rejects every live group.
				require.Equal(t, "test/", test.groups.prefix)
			}
		})
	}
}
