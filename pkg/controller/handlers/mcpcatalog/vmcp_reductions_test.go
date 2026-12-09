package mcpcatalog

import (
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/stretchr/testify/require"
)

func TestReduceCatalogVMCPDropsOnlyInvalidProfiles(t *testing.T) {
	everyone := []types.Subject{{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}}
	allComponents := types.VMCPProfilePermissions{AllowAllComponents: true}
	existing := &v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Profiles: []types.VMCPProfile{
		// A stored profile from before names were required no longer validates.
		{ID: "legacy", Subjects: everyone, Permissions: allComponents},
		{ID: "readers", Name: "readers", Subjects: everyone, Permissions: allComponents},
	}}}}
	requested := &types.VMCPManifest{Profiles: []types.VMCPProfile{
		{ID: "legacy", Name: "legacy", Subjects: everyone, Permissions: allComponents},
		{ID: "readers", Name: "readers", Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, Permissions: allComponents},
	}}

	reduced := reduceCatalogVMCP(existing, requested, true)

	require.NotNil(t, reduced)
	require.Len(t, reduced.Spec.Manifest.Profiles, 1)
	require.Equal(t, "readers", reduced.Spec.Manifest.Profiles[0].ID)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, reduced.Spec.Manifest.Profiles[0].Subjects)
}

func TestReduceCatalogVMCPNarrowsAllToolsToNone(t *testing.T) {
	everyone := []types.Subject{{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}}
	existing := &v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
		Components: []types.VMCPComponent{{ID: "x", Name: "X"}},
		Profiles: []types.VMCPProfile{
			{ID: "readers", Name: "readers", Subjects: everyone, Permissions: types.VMCPProfilePermissions{
				AllowedComponents: map[string]types.VMCPComponentSet{"x": {}},
			}},
		},
	}}}
	requested := &types.VMCPManifest{
		Components: []types.VMCPComponent{{ID: "x", Name: "X"}},
		Profiles: []types.VMCPProfile{
			{ID: "readers", Name: "readers", Subjects: everyone, Permissions: types.VMCPProfilePermissions{
				AllowedComponents: map[string]types.VMCPComponentSet{"x": {AllowedTools: []string{}}},
			}},
		},
	}

	reduced := reduceCatalogVMCP(existing, requested, true)

	// A nil AllowedTools grants every tool, so narrowing it to an empty list must not look unchanged.
	require.NotNil(t, reduced)
	tools := reduced.Spec.Manifest.Profiles[0].Permissions.AllowedComponents["x"].AllowedTools
	require.NotNil(t, tools)
	require.Empty(t, tools)
}
