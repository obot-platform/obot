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

func TestReduceCatalogVMCPNarrowsEachProfileSeparately(t *testing.T) {
	everyone := []types.Subject{{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}}
	user42 := []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}
	allComponents := types.VMCPProfilePermissions{AllowAllComponents: true}
	// The requested writers profile names a component that does not exist.
	brokenWriters := types.VMCPProfile{ID: "writers", Name: "writers", Subjects: everyone, Permissions: types.VMCPProfilePermissions{
		AllowedComponents: map[string]types.VMCPComponentSet{"typo": {}},
	}}
	tests := []struct {
		name      string
		requested []types.VMCPProfile
		// wantReaders is the deployed readers profile's subjects after the reduction; nil means
		// the profile was revoked.
		wantReaders []types.Subject
	}{
		{
			name: "narrowed despite another broken profile",
			requested: []types.VMCPProfile{
				{ID: "readers", Name: "readers", Subjects: user42, Permissions: allComponents},
				brokenWriters,
			},
			wantReaders: user42,
		},
		{
			name: "broken profile left as deployed",
			requested: []types.VMCPProfile{
				{ID: "readers", Name: "readers", Subjects: []types.Subject{
					{Type: types.SubjectTypeObotGroup, ID: "eng"},
					{Type: types.SubjectTypeUser, ID: ""},
				}, Permissions: allComponents},
			},
			wantReaders: everyone,
		},
		{
			name: "duplicated ID left as deployed",
			requested: []types.VMCPProfile{
				{ID: "readers", Name: "readers", Subjects: user42, Permissions: allComponents},
				{ID: "readers", Name: "readers-again", Subjects: user42, Permissions: allComponents},
			},
			wantReaders: everyone,
		},
		{
			name:        "profile removed from Git is revoked",
			requested:   []types.VMCPProfile{brokenWriters},
			wantReaders: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			existing := &v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{{ID: "x", Name: "X"}},
				Profiles: []types.VMCPProfile{
					{ID: "readers", Name: "readers", Subjects: everyone, Permissions: allComponents},
				},
			}}}
			requested := &types.VMCPManifest{
				Components: []types.VMCPComponent{{ID: "x", Name: "X"}},
				Profiles:   tt.requested,
			}

			profiles := existing.Spec.Manifest.Profiles
			if reduced := reduceCatalogVMCP(existing, requested, true); reduced != nil {
				profiles = reduced.Spec.Manifest.Profiles
			}

			if tt.wantReaders == nil {
				require.Empty(t, profiles)
				return
			}
			require.Len(t, profiles, 1)
			require.Equal(t, tt.wantReaders, profiles[0].Subjects)
		})
	}
}
