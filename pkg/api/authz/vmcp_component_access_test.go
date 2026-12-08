package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/adminmcp"
	"github.com/obot-platform/obot/pkg/api/operations"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestCheckVMCPComponentAccessUsesOwner(t *testing.T) {
	entry := &v1.MCPServerCatalogEntry{
		Name:      "entry",
		Namespace: system.DefaultNamespace,
		Spec:      v1.MCPServerCatalogEntrySpec{MCPCatalogName: system.DefaultCatalog},
	}
	for _, tc := range []struct {
		name       string
		ownerID    string
		allowedID  string
		wantError  string
		wantLookup bool
	}{
		{
			name:       "admin access does not grant owner access",
			ownerID:    "2",
			allowedID:  "1",
			wantError:  "access denied",
			wantLookup: true,
		},
		{
			name:       "owner access permits admin edit without admin catalog access",
			ownerID:    "2",
			allowedID:  "2",
			wantLookup: true,
		},
		{
			name:      "owner editing own resource needs no lookup",
			ownerID:   "1",
			allowedID: "1",
		},
		{
			name: "shared resource needs no owner catalog access",
		},
		{
			name:      "invalid owner fails closed",
			ownerID:   "invalid",
			wantError: "invalid VMCP owner ID",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authorizer := newCatalogEntryTestAuthorizer(t, nil, &v1.AccessControlRule{
				Name:      "access",
				Namespace: system.DefaultNamespace,
				Spec: v1.AccessControlRuleSpec{
					MCPCatalogID: system.DefaultCatalog,
					Manifest: types.AccessControlRuleManifest{
						Subjects:  []types.Subject{{Type: types.SubjectTypeUser, ID: tc.allowedID}},
						Resources: []types.Resource{{Type: types.ResourceTypeMCPServerCatalogEntry, ID: entry.Name}},
					},
				},
			})
			lookedUp := false
			err := CheckVMCPComponentAccess(t.Context(), &user.DefaultInfo{UID: "1", Groups: []string{types.GroupAdmin}}, tc.ownerID, entry, authorizer.acrHelper,
				func(_ context.Context, ownerID uint) (user.Info, error) {
					lookedUp = true
					require.Equal(t, uint(2), ownerID)
					return &user.DefaultInfo{UID: "2"}, nil
				})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantLookup, lookedUp)
		})
	}

	t.Run("owner lookup failure fails closed", func(t *testing.T) {
		lookupErr := errors.New("user not found")
		err := CheckVMCPComponentAccess(t.Context(), &user.DefaultInfo{UID: "1"}, "2", entry, nil,
			func(context.Context, uint) (user.Info, error) { return nil, lookupErr })
		require.ErrorIs(t, err, lookupErr)
	})
}

func TestBuiltinCatalogEntryAccess(t *testing.T) {
	storage := clientfake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
	require.NoError(t, adminmcp.EnsureCatalogEntry(t.Context(), storage))
	var (
		entry v1.MCPServerCatalogEntry
		rule  v1.AccessControlRule
	)
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: adminmcp.EntryID}, &entry))
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: adminmcp.AccessRuleID}, &rule))
	authorizer := newCatalogEntryTestAuthorizer(t, nil, &rule)

	for _, tc := range []struct {
		name    string
		groups  []string
		canRead bool
	}{
		{
			name:   "basic",
			groups: []string{types.GroupBasic},
		},
		{
			name:   "auditor",
			groups: []string{types.GroupAuditor, types.GroupBasic},
		},
		{
			name:    "read-only admin",
			groups:  []string{types.GroupAdminReadonly, types.GroupBasic},
			canRead: true,
		},
		{
			name:    "admin",
			groups:  []string{types.GroupAdmin, types.GroupAdminReadonly},
			canRead: true,
		},
		{
			name:    "owner",
			groups:  []string{types.GroupOwner, types.GroupAdmin, types.GroupAdminReadonly},
			canRead: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &user.DefaultInfo{UID: "1", Groups: tc.groups, Extra: map[string][]string{"obot_groups": tc.groups}}
			allowed, err := operations.CanReadCatalogEntry(t.Context(), caller, &entry, authorizer.acrHelper)
			require.NoError(t, err)
			require.Equal(t, tc.canRead, allowed)

			// The default rule decides whether a personal vMCP may hold the component.
			err = CheckVMCPComponentAccess(t.Context(), caller, "1", &entry, authorizer.acrHelper, nil)
			if tc.canRead {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "access denied to catalog entry")
			}
		})
	}
}
