package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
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
	entry := &v1.MCPServerCatalogEntry{
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: system.DefaultCatalog,
			Manifest:       types.MCPServerCatalogEntryManifest{Runtime: types.RuntimeBuiltin},
		},
	}
	for _, tc := range []struct {
		name         string
		groups       []string
		canRead      bool
		canConfigure bool
	}{
		{
			name:   "basic",
			groups: []string{types.GroupBasic},
		},
		{
			name:    "read-only admin",
			groups:  []string{types.GroupAdminReadonly, types.GroupBasic},
			canRead: true,
		},
		{
			name:    "auditor",
			groups:  []string{types.GroupAdminReadonly, types.GroupAuditor, types.GroupBasic},
			canRead: true,
		},
		{
			name:         "admin",
			groups:       []string{types.GroupAdmin, types.GroupAdminReadonly, types.GroupBasic},
			canRead:      true,
			canConfigure: true,
		},
		{
			name:         "owner",
			groups:       []string{types.GroupOwner, types.GroupAdmin, types.GroupAdminReadonly, types.GroupBasic},
			canRead:      true,
			canConfigure: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &user.DefaultInfo{UID: "1", Groups: tc.groups}
			allowed, err := operations.CanReadCatalogEntry(t.Context(), caller, entry, nil)
			require.NoError(t, err)
			require.Equal(t, tc.canRead, allowed)
			require.Equal(t, tc.canConfigure, operations.CanConfigureCatalogEntry(caller, entry.Spec.Manifest.Runtime))

			// A personal vMCP keeps the component while its owner can still read the entry.
			err = CheckVMCPComponentAccess(t.Context(), caller, "1", entry, nil, nil)
			if tc.canRead {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "access denied to catalog entry")
			}
		})
	}
}
