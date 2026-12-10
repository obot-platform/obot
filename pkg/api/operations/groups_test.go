package operations_test

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

type fakeProviders struct {
	name string
	err  error
}

func (f fakeProviders) GetConfiguredAuthProvider(context.Context) (string, error) {
	return f.name, f.err
}

func (fakeProviders) URLForAuthProvider(context.Context, string, string) (url.URL, error) {
	return url.URL{Scheme: "http", Host: "provider"}, nil
}

// fakeGroups serves pages pages of perPage groups each, with a cursor on every page but the last. emptyFrom, when set,
// makes that page and later ones empty but still carry a cursor; sameCursor makes every cursor identical.
type fakeGroups struct {
	pages      int
	perPage    int
	emptyFrom  int
	sameCursor bool
	filters    []string
	namespace  string
	name       string
}

func (f *fakeGroups) ListAuthGroups(_ context.Context, _, namespace, name string, opts gclient.ListAuthGroupsOptions) (gclient.ListAuthGroupsResult, error) {
	f.filters = append(f.filters, opts.NameFilter)
	f.namespace, f.name = namespace, name
	page := len(f.filters)
	result := gclient.ListAuthGroupsResult{}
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

func TestSearchGroupsForAdmin(t *testing.T) {
	admin := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}
	basic := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleBasic.Groups()}}

	for _, test := range []struct {
		name          string
		caller        kuser.Info
		providers     fakeProviders
		groups        *fakeGroups
		wantCount     int
		wantTruncated bool
		wantCalls     int
		wantErr       string
	}{
		{
			name:      "no provider",
			caller:    admin,
			providers: fakeProviders{},
			groups:    &fakeGroups{pages: 1, perPage: 2},
			wantCalls: 0,
		},
		{
			name:      "single page",
			caller:    admin,
			providers: fakeProviders{name: "github-auth-provider"},
			groups:    &fakeGroups{pages: 1, perPage: 2},
			wantCount: 2,
			wantCalls: 1,
		},
		{
			name:          "paged past the cap",
			caller:        admin,
			providers:     fakeProviders{name: "github-auth-provider"},
			groups:        &fakeGroups{pages: 10, perPage: gclient.MaxGroupPageSize},
			wantCount:     operations.MaxGroupSearchResults,
			wantTruncated: true,
			wantCalls:     5,
		},
		{
			name:      "exactly the cap without a cursor",
			caller:    admin,
			providers: fakeProviders{name: "github-auth-provider"},
			groups:    &fakeGroups{pages: 5, perPage: gclient.MaxGroupPageSize},
			wantCount: operations.MaxGroupSearchResults,
			wantCalls: 5,
		},
		{
			name:          "exactly the cap with a cursor",
			caller:        admin,
			providers:     fakeProviders{name: "github-auth-provider"},
			groups:        &fakeGroups{pages: 6, perPage: gclient.MaxGroupPageSize},
			wantCount:     operations.MaxGroupSearchResults,
			wantTruncated: true,
			wantCalls:     5,
		},
		{
			name:      "empty page with a cursor",
			caller:    admin,
			providers: fakeProviders{name: "github-auth-provider"},
			groups:    &fakeGroups{pages: 10, perPage: 2, emptyFrom: 2},
			wantCount: 2,
			wantCalls: 2,
		},
		{
			name:      "repeated cursor",
			caller:    admin,
			providers: fakeProviders{name: "github-auth-provider"},
			groups:    &fakeGroups{pages: 10, perPage: 2, sameCursor: true},
			wantCount: 4,
			wantCalls: 2,
		},
		{
			name:      "basic caller",
			caller:    basic,
			providers: fakeProviders{name: "github-auth-provider"},
			groups:    &fakeGroups{pages: 1, perPage: 2},
			wantErr:   "administrative read access is required to search groups",
		},
		{
			name:      "provider error",
			caller:    admin,
			providers: fakeProviders{err: errors.New("boom")},
			groups:    &fakeGroups{pages: 1, perPage: 2},
			wantErr:   "boom",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, truncated, err := operations.SearchGroupsForAdmin(t.Context(), test.groups, test.providers, test.caller, "eng")
			if test.wantErr != "" {
				require.ErrorContains(t, err, test.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, got, test.wantCount)
			require.Equal(t, test.wantTruncated, truncated)
			require.Len(t, test.groups.filters, test.wantCalls)
			for _, f := range test.groups.filters {
				require.Equal(t, "eng", f)
			}
			if test.wantCalls > 0 {
				require.Equal(t, system.DefaultNamespace, test.groups.namespace)
				require.Equal(t, test.providers.name, test.groups.name)
			}
		})
	}
}
