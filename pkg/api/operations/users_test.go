package operations_test

import (
	"context"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

type fakeUsers struct{}

func (fakeUsers) Users(context.Context, gatewaytypes.UserQuery) ([]gatewaytypes.User, error) {
	return []gatewaytypes.User{
		{ID: 1, Email: "alice@example.com", DisplayName: "Alice", Role: types.RoleBasic},
		{ID: 2, Email: "bob@example.com", DisplayName: "Bob", Role: types.RoleBasic},
		{ID: 3, Username: "bootstrap", Role: types.RoleBasic},
	}, nil
}

func (fakeUsers) GetUserGroupMemberships(context.Context, []uint) (map[uint][]string, error) {
	return map[uint][]string{1: {"admins"}}, nil
}

func (fakeUsers) ResolveUserEffectiveRolesBulk(context.Context, []gatewaytypes.User, map[uint][]string) (map[uint]types.Role, error) {
	return map[uint]types.Role{1: types.RoleAdmin}, nil
}

func (fakeUsers) SCIMManagedUsers(context.Context, []uint) (map[uint]struct{}, error) {
	return map[uint]struct{}{2: {}}, nil
}

func (fakeUsers) RecoveryUsers(context.Context) (map[uint]struct{}, error) {
	return nil, nil
}

func TestSearchUsersForAdmin(t *testing.T) {
	admin := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}

	for _, test := range []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "empty query returns all non-bootstrap users",
			query: "",
			want:  []string{"1", "2"},
		},
		{
			name:  "case-insensitive display name",
			query: "ALICE",
			want:  []string{"1"},
		},
		{
			name:  "email substring",
			query: "example.com",
			want:  []string{"1", "2"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := operations.SearchUsersForAdmin(t.Context(), fakeUsers{}, admin, test.query)
			require.NoError(t, err)
			var ids []string
			for _, u := range got {
				ids = append(ids, u.ID)
				if u.ID == "1" {
					require.Equal(t, types.RoleAdmin, u.EffectiveRole)
				}
			}
			require.ElementsMatch(t, test.want, ids)
		})
	}

	basic := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleBasic.Groups()}}
	_, err := operations.SearchUsersForAdmin(t.Context(), fakeUsers{}, basic, "")
	require.ErrorContains(t, err, "search users")
}
