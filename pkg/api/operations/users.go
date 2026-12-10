package operations

import (
	"context"
	"fmt"
	"slices"
	"strings"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

// UserDirectory is the part of the gateway client that builds the admin view of users.
type UserDirectory interface {
	Users(ctx context.Context, query types.UserQuery) ([]types.User, error)
	GetUserGroupMemberships(ctx context.Context, userIDs []uint) (map[uint][]string, error)
	ResolveUserEffectiveRolesBulk(ctx context.Context, users []types.User, userGroupMemberships map[uint][]string) (map[uint]types2.Role, error)
	SCIMManagedUsers(ctx context.Context, userIDs []uint) (map[uint]struct{}, error)
	RecoveryUsers(ctx context.Context) (map[uint]struct{}, error)
}

// SetSCIMManagement reports the user with userID as managed by SCIM if SCIMManagedUsers returned them in managed.
func SetSCIMManagement(user *types2.User, userID uint, managed map[uint]struct{}) {
	if _, ok := managed[userID]; ok {
		user.ManagementSource = types2.UserManagementSourceSCIM
	}
}

// RecoveryAuthProvider returns the auth provider to show for a user in a listing: obot-recovery for a support recovery
// user, so the UI can label it, and none otherwise.
func RecoveryAuthProvider(recovery map[uint]struct{}, userID uint) string {
	if _, ok := recovery[userID]; ok {
		return system.RecoveryAuthProvider
	}
	return ""
}

// AdminUserView lists users with their effective roles, groups and management source. Requiring an email (or the
// internal flag) also filters out the bootstrap user, which has neither. Don't filter by username: any user can rename
// themself to "bootstrap".
func AdminUserView(ctx context.Context, users UserDirectory, query types.UserQuery) ([]types2.User, error) {
	all, err := users.Users(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to get users: %v", err)
	}

	validUsers := make([]types.User, 0, len(all))
	userIDs := make([]uint, 0, len(all))
	for _, user := range all {
		if user.Email != "" || user.Internal {
			validUsers = append(validUsers, user)
			userIDs = append(userIDs, user.ID)
		}
	}

	userGroupMemberships, err := users.GetUserGroupMemberships(ctx, userIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get user group memberships: %v", err)
	}

	effectiveRoles, err := users.ResolveUserEffectiveRolesBulk(ctx, validUsers, userGroupMemberships)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve effective roles: %v", err)
	}

	managed, err := users.SCIMManagedUsers(ctx, userIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get SCIM-provisioned users: %v", err)
	}

	recovery, err := users.RecoveryUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get support recovery users: %v", err)
	}

	items := make([]types2.User, 0, len(validUsers))
	for _, user := range validUsers {
		effectiveRole := user.Role
		if role, ok := effectiveRoles[user.ID]; ok {
			effectiveRole = role
		}

		result := types.ConvertUserWithEffectiveRole(&user, RecoveryAuthProvider(recovery, user.ID), effectiveRole)
		result.AuthProviderGroups = userGroupMemberships[user.ID]
		SetSCIMManagement(result, user.ID, managed)
		items = append(items, *result)
	}
	return items, nil
}

// SearchUsersForAdmin returns the admin view of users whose display name, username or email contains query.
func SearchUsersForAdmin(ctx context.Context, users UserDirectory, caller kuser.Info, query string) ([]types2.User, error) {
	if err := RequireAdminRead(caller, "search users"); err != nil {
		return nil, err
	}
	all, err := AdminUserView(ctx, users, types.UserQuery{})
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(query)
	return slices.DeleteFunc(all, func(u types2.User) bool {
		return !slices.ContainsFunc([]string{u.DisplayName, u.Username, u.Email}, func(f string) bool {
			return strings.Contains(strings.ToLower(f), query)
		})
	}), nil
}
