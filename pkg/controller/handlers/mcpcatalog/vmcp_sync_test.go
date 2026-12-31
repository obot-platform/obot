package mcpcatalog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/mcp"
	catalogvalidation "github.com/obot-platform/obot/pkg/mcpcatalog"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/version"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// staleVMCPListClient lists vMCPs at an older static configuration revision than storage holds.
type staleVMCPListClient struct {
	kclient.WithWatch
}

// Fail only the vMCP apply, after credential preparation has completed.
type vmcpApplyFailureClient struct {
	kclient.WithWatch
	failName string
}

func TestCatalogSyncVMCPFromDirectory(t *testing.T) {
	dir := t.TempDir()
	entry := `type: entry
entryKey: search
name: Search
shortDescription: Search
description: Search
icon: icon
runtime: npx
npxConfig:
  package: search
config:
  - key: TOKEN
    usage: env
    required: true
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(entry), 0o600))

	vmcpPath := filepath.Join(dir, "vmcp.yaml")
	vmcp := `type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - name: Search
    id: search
    mcpServerCatalogEntryKey: search
    configuration:
      - key: TOKEN
        policy: fixed
        value: secret
`
	require.NoError(t, os.WriteFile(vmcpPath, []byte(vmcp), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	sync := func() *v1.MCPCatalog {
		t.Helper()
		current := &v1.MCPCatalog{}
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		current.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
		require.NoError(t, client.Update(t.Context(), current))
		require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: current}, &parseTestResponse{}))
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		return current
	}

	require.Empty(t, sync().Status.SyncErrors)
	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)

	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	first := vmcps.Items[0]
	require.Equal(t, dir, first.Spec.SourceURL)
	require.Nil(t, first.Spec.Adopted)
	require.True(t, catalogOwnsVMCP(&first, catalog.Name))
	require.Equal(t, entries.Items[0].Name, first.Spec.Manifest.Components[0].MCPServerCatalogEntryID)
	require.Equal(t, "Search", first.Spec.Manifest.Components[0].CatalogEntry.Manifest.Name)
	require.NotEmpty(t, first.Spec.Manifest.Components[0].ID)
	require.Empty(t, first.Spec.Manifest.Components[0].Configuration[0].Value)
	require.NotContains(t, first.Name, "/")

	credential, err := handler.gatewayClient.RevealCredential(t.Context(),
		[]string{vmcpconfig.StaticConfigurationCredentialContext(first.Name)},
		vmcpconfig.StaticConfigurationCredentialName(&first),
	)
	require.NoError(t, err)
	require.Equal(t, "secret", credential.Secrets[vmcpconfig.ConfigurationKey(first.Spec.Manifest.Components[0].ID, "TOKEN")])

	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, first.Name, vmcps.Items[0].Name)
	require.Equal(t, first.Spec.Manifest.Components[0].ID, vmcps.Items[0].Spec.Manifest.Components[0].ID)

	renamed := strings.Replace(vmcp, "name: Search", "name: Renamed Search", 1)
	renamed = strings.Replace(renamed, "        value: secret\n", "", 1)
	require.NoError(t, os.WriteFile(vmcpPath, []byte(renamed), 0o600))
	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Equal(t, first.Spec.Manifest.Components[0].ID, vmcps.Items[0].Spec.Manifest.Components[0].ID)
	credential, err = handler.gatewayClient.RevealCredential(t.Context(),
		[]string{vmcpconfig.StaticConfigurationCredentialContext(first.Name)},
		vmcpconfig.StaticConfigurationCredentialName(&vmcps.Items[0]))
	require.NoError(t, err)
	require.Equal(t, "secret", credential.Secrets[vmcpconfig.ConfigurationKey(first.Spec.Manifest.Components[0].ID, "TOKEN")])

	updatedEntry := strings.Replace(entry, "description: Search", "description: Updated search", 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(updatedEntry), 0o600))
	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Equal(t, "Updated search", vmcps.Items[0].Spec.Manifest.Components[0].CatalogEntry.Manifest.Description)
	require.Equal(t, first.Spec.Manifest.Components[0].ID, vmcps.Items[0].Spec.Manifest.Components[0].ID)

	// Simulate a migrated vMCP created before stable references were retained.
	vmcps.Items[0].Spec.ComponentCatalogReferences = nil
	vmcps.Items[0].Spec.Manifest.Components[0].ForceSingleUser = true
	require.NoError(t, client.Update(t.Context(), &vmcps.Items[0]))
	for _, entryName := range []string{"Renamed Entry", "Renamed Again"} {
		renamedEntry := strings.Replace(updatedEntry, "name: Search", "name: "+entryName, 1)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(renamedEntry), 0o600))
		require.Empty(t, sync().Status.SyncErrors)
		require.NoError(t, client.List(t.Context(), &vmcps))
		current := &vmcps.Items[0]
		component := current.Spec.Manifest.Components[0]
		require.Equal(t, first.Spec.Manifest.Components[0].ID, component.ID)
		require.NotEqual(t, first.Spec.Manifest.Components[0].MCPServerCatalogEntryID, component.MCPServerCatalogEntryID)
		require.True(t, component.ForceSingleUser)
		require.Equal(t, dir+"::search", current.Spec.ComponentCatalogReferences[component.ID])
		credential, err = handler.gatewayClient.RevealCredential(t.Context(),
			[]string{vmcpconfig.StaticConfigurationCredentialContext(first.Name)},
			vmcpconfig.StaticConfigurationCredentialName(current))
		require.NoError(t, err)
		require.Equal(t, "secret", credential.Secrets[vmcpconfig.ConfigurationKey(component.ID, "TOKEN")])
	}
	lastEntryID := vmcps.Items[0].Spec.Manifest.Components[0].MCPServerCatalogEntryID

	broken := `type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - name: Search
    id: search
    mcpServerCatalogEntryKey: missing
`
	require.NoError(t, os.WriteFile(vmcpPath, []byte(broken), 0o600))
	require.Contains(t, sync().Status.SyncErrors[dir], "was not found")
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, lastEntryID, vmcps.Items[0].Spec.Manifest.Components[0].MCPServerCatalogEntryID)

	require.NoError(t, os.Remove(vmcpPath))
	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.NotNil(t, vmcps.Items[0].DeletionTimestamp)
}

func TestCatalogSyncRejectsVMCPMissingRequiredFixedValue(t *testing.T) {
	dir := t.TempDir()
	entry := `type: entry
entryKey: obot-gitlab
name: GitLab
shortDescription: GitLab
description: GitLab
icon: icon
runtime: npx
npxConfig:
  package: gitlab
config:
  - key: GITLAB_PERSONAL_ACCESS_TOKEN
    usage: env
    required: true
    sensitive: true
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(entry), 0o600))
	vmcp := `type: vmcp
displayName: RepoAccessfixed
components:
  - name: Gitlab
    id: gitlab
    mcpServerCatalogEntryKey: obot-gitlab
    configuration:
      - key: GITLAB_PERSONAL_ACCESS_TOKEN
        policy: fixed
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(vmcp), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	current := &v1.MCPCatalog{}
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
	current.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	require.NoError(t, client.Update(t.Context(), current))
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: current}, &parseTestResponse{}))
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))

	require.Contains(t, current.Status.SyncErrors[dir], `component "Gitlab" required configuration "GITLAB_PERSONAL_ACCESS_TOKEN" must set a fixed value or secretBinding`)
	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Empty(t, vmcps.Items)
}

func TestCatalogSyncVMCPCrossSourceReference(t *testing.T) {
	vmcpDir, entryDir := t.TempDir(), t.TempDir()
	entry := `entryKey: search
name: Search
shortDescription: Search
description: Search
icon: icon
runtime: npx
npxConfig:
  package: search
`
	require.NoError(t, os.WriteFile(filepath.Join(entryDir, "entry.yaml"), []byte(entry), 0o600))

	vmcp := fmt.Sprintf(`type: vmcp
displayName: Bundle
components:
  - name: Search
    id: search-component
    mcpServerCatalogEntryKey: %q
profiles:
  - name: admins
    subjects:
      - type: obotGroup
        id: admin
    vmcpPermissions:
      allowedComponents:
        search-component: {}
`, entryDir+"::search")
	require.NoError(t, os.WriteFile(filepath.Join(vmcpDir, "vmcp.yaml"), []byte(vmcp), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{vmcpDir, entryDir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)

	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.NotEmpty(t, vmcps.Items[0].Spec.Manifest.Components[0].CatalogEntry.Manifest.Name)
	require.Equal(t, "search-component", vmcps.Items[0].Spec.Manifest.Components[0].ID)
}

func TestCatalogSyncAdoptsOrphanedVMCP(t *testing.T) {
	dir := t.TempDir()
	entry := `entryKey: search
name: Search
shortDescription: Search
description: Search
icon: icon
runtime: npx
npxConfig:
  package: search
`
	vmcp := `type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - name: Search
    id: original-component
    mcpServerCatalogEntryKey: search
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(entry), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(vmcp), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	objects, _, err := (&Handler{}).readMCPCatalog(t.Context(), catalog.Name, dir, "")
	require.NoError(t, err)
	var desired *v1.VMCP
	for _, object := range objects {
		if candidate, ok := object.(*v1.VMCP); ok {
			desired = candidate
		}
	}
	require.NotNil(t, desired)

	migrated := &v1.VMCP{
		Name:      desired.Name,
		Namespace: catalog.Namespace,
		Spec: v1.VMCPSpec{
			LegacySlug: "old-slug",
			Adopted:    new(false),
			Manifest: types.VMCPManifest{
				DisplayName: "Bundle",
				Components: []types.VMCPComponent{{
					ID:                      "original-component",
					Name:                    "Old Search",
					ForceSingleUser:         true,
					MCPServerCatalogEntryID: objects[0].GetName(),
				}},
			},
		},
	}
	client := newCatalogFakeClient(catalog, migrated)
	handler := newParseTestHandler(t)
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)

	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, migrated.Name, vmcps.Items[0].Name)
	require.Equal(t, "original-component", vmcps.Items[0].Spec.Manifest.Components[0].ID)
	require.True(t, vmcps.Items[0].Spec.Manifest.Components[0].ForceSingleUser)
	require.Equal(t, "old-slug", vmcps.Items[0].Spec.LegacySlug)
	require.True(t, catalogOwnsVMCP(&vmcps.Items[0], catalog.Name))
	require.Equal(t, new(true), vmcps.Items[0].Spec.Adopted)
	require.Equal(t, dir, vmcps.Items[0].Spec.SourceURL)

	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	catalog.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
	require.NoError(t, client.Update(t.Context(), catalog))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(strings.Replace(vmcp, "displayName: Bundle", "displayName: Renamed", 1)), 0o600))
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, migrated.Name, vmcps.Items[0].Name)
	require.Equal(t, "Renamed", vmcps.Items[0].Spec.Manifest.DisplayName)
	require.True(t, vmcps.Items[0].Spec.Manifest.Components[0].ForceSingleUser)
	require.Equal(t, new(true), vmcps.Items[0].Spec.Adopted)
}

func TestCatalogSyncAdoptsGeneratedVMCPCatalogYAML(t *testing.T) {
	dir := t.TempDir()
	entry := `entryKey: search
name: Search
shortDescription: Search
description: Search
icon: icon
runtime: npx
npxConfig:
  package: search
`
	// This is the shape obot mcp generate-vmcp-catalog-yaml writes: explicit IDs keep
	// the migrated component identity, and profiles refer to those IDs.
	vmcp := `type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - id: default-search
    name: Search
    mcpServerCatalogEntryKey: search
profiles:
  - name: everyone
    subjects:
      - type: selector
        id: '*'
    vmcpPermissions:
      allowedComponents:
        default-search:
          allowedTools: null
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(entry), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(vmcp), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	objects, _, err := (&Handler{}).readMCPCatalog(t.Context(), catalog.Name, dir, "")
	require.NoError(t, err)

	migrated := &v1.VMCP{
		Name:      catalogvalidation.VMCPName(catalog.Name, dir, "bundle", "Bundle"),
		Namespace: catalog.Namespace,
		Spec: v1.VMCPSpec{
			LegacySlug:        "old-slug",
			Adopted:           new(false),
			AdoptionSourceURL: dir,
			AdoptionEntryKey:  "bundle",
			Manifest: types.VMCPManifest{
				DisplayName: "Bundle",
				Components: []types.VMCPComponent{{
					ID:                      "default-search",
					Name:                    "Search",
					ForceSingleUser:         true,
					MCPServerCatalogEntryID: objects[0].GetName(),
				}},
			},
		},
	}
	client := newCatalogFakeClient(catalog, migrated)
	handler := newParseTestHandler(t)
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)

	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	adopted := vmcps.Items[0]
	require.Equal(t, migrated.Name, adopted.Name)
	require.Equal(t, new(true), adopted.Spec.Adopted)
	require.Equal(t, dir, adopted.Spec.SourceURL)
	require.Equal(t, "default-search", adopted.Spec.Manifest.Components[0].ID)
	require.True(t, adopted.Spec.Manifest.Components[0].ForceSingleUser)
	require.Contains(t, adopted.Spec.Manifest.Profiles[0].Permissions.AllowedComponents, "default-search")
}

func TestCatalogSyncDoesNotOverwriteUnmanagedVMCP(t *testing.T) {
	catalog := testCatalog()
	existing := &v1.VMCP{
		Name:      "vmcp1conflict",
		Namespace: catalog.Namespace,
		Spec: v1.VMCPSpec{
			LegacySlug: "local-composite",
			Manifest:   types.VMCPManifest{DisplayName: "Manual"},
		},
	}
	desired := &v1.VMCP{
		Name:      existing.Name,
		Namespace: catalog.Namespace,
		Spec: v1.VMCPSpec{
			SourceURL: "source",
			Manifest:  types.VMCPManifest{DisplayName: "Catalog"},
		},
	}

	objects, _, syncErrors, err := (&Handler{}).prepareCatalogVMCPs(t.Context(), newCatalogFakeClient(existing), catalog, []kclient.Object{desired}, nil, nil, nil)
	require.NoError(t, err)
	require.Empty(t, objects)
	require.Contains(t, syncErrors["source"], "conflicts")
}

func (c *vmcpApplyFailureClient) Patch(ctx context.Context, obj kclient.Object, patch kclient.Patch, opts ...kclient.PatchOption) error {
	if obj.GetName() == c.failName {
		return fmt.Errorf("injected vMCP apply failure")
	}
	return c.WithWatch.Patch(ctx, obj, patch, opts...)
}

func TestCatalogSyncPreservesCredentialsOnApplyFailure(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove configuration=%t", remove), func(t *testing.T) {
			dir := t.TempDir()
			content := `- type: entry
  entryKey: search
  name: Search
  shortDescription: Search
  description: Search
  icon: icon
  runtime: npx
  npxConfig:
    package: search
  config:
    - key: TOKEN
      usage: env
- type: vmcp
  entryKey: bundle
  displayName: Bundle
  components:
    - name: Search
      id: search
      mcpServerCatalogEntryKey: search
      configuration:
        - key: TOKEN
          policy: fixed
          value: original-secret
`
			path := filepath.Join(dir, "catalog.yaml")
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			catalog := testCatalog()
			catalog.Spec.SourceURLs = []string{dir}
			client := &vmcpApplyFailureClient{WithWatch: newCatalogFakeClient(catalog)}
			handler := newParseTestHandler(t)
			sync := func() error {
				t.Helper()
				require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
				return handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{})
			}
			require.NoError(t, sync())
			var list v1.VMCPList
			require.NoError(t, client.List(t.Context(), &list))
			require.Len(t, list.Items, 1)
			original := list.Items[0]
			key := vmcpconfig.ConfigurationKey(original.Spec.Manifest.Components[0].ID, "TOKEN")
			read := func(vmcp *v1.VMCP) map[string]string {
				t.Helper()
				credential, err := handler.gatewayClient.RevealCredential(t.Context(),
					[]string{vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name)},
					vmcpconfig.StaticConfigurationCredentialName(vmcp))
				require.NoError(t, err)
				return credential.Secrets
			}
			require.Equal(t, "original-secret", read(&original)[key])

			updated := strings.Replace(content, "value: original-secret", "value: replacement-secret", 1)
			if remove {
				updated = strings.Split(content, "      configuration:")[0]
			}
			require.NoError(t, os.WriteFile(path, []byte(updated), 0o600))
			require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
			catalog.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
			require.NoError(t, client.Update(t.Context(), catalog))
			client.failName = original.Name
			for range 2 {
				require.ErrorContains(t, sync(), "injected vMCP apply failure")
				var stored v1.VMCP
				require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(&original), &stored))
				require.Equal(t, original.Spec, stored.Spec)
				require.Equal(t, "original-secret", read(&stored)[key])
			}

			client.failName = ""
			require.NoError(t, sync())
			var stored v1.VMCP
			require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(&original), &stored))
			if remove {
				require.Empty(t, read(&stored))
			} else {
				require.Equal(t, "replacement-secret", read(&stored)[key])
			}
			require.Equal(t, "original-secret", read(&original)[key])
		})
	}
}

func TestCatalogVMCPComponentReferenceMatching(t *testing.T) {
	for _, source := range []string{"source", "other-source"} {
		t.Run(source, func(t *testing.T) {
			existing := &v1.VMCP{Spec: v1.VMCPSpec{
				ComponentCatalogReferences: map[string]string{"stable-id": source + "::search"},
				Manifest: types.VMCPManifest{Components: []types.VMCPComponent{{
					ID:                      "stable-id",
					Name:                    "Search",
					MCPServerCatalogEntryID: "old-entry",
					ForceSingleUser:         true,
				}}},
			}}
			desired := &v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{{
				Name:                    "Search",
				MCPServerCatalogEntryID: "search",
			}}}}}
			entry := &v1.MCPServerCatalogEntry{Name: "renamed-entry"}
			require.NoError(t, resolveCatalogVMCPComponents(desired, existing, "source", map[string]*v1.MCPServerCatalogEntry{"source::search": entry}, nil))
			component := desired.Spec.Manifest.Components[0]
			if source == "source" {
				require.Equal(t, "stable-id", component.ID)
				require.True(t, component.ForceSingleUser)
			} else {
				require.NotEqual(t, "stable-id", component.ID)
				require.False(t, component.ForceSingleUser)
			}
			require.Equal(t, "source::search", desired.Spec.ComponentCatalogReferences[component.ID])
		})
	}
}

func TestCatalogVMCPComponentMatching(t *testing.T) {
	entry := &v1.MCPServerCatalogEntry{Name: "entry-id"}
	entry.Spec.Manifest.Name = "Search"
	previous := types.VMCPComponent{
		ID:                      "stable-id",
		ForceSingleUser:         true,
		Name:                    "Old Name",
		MCPServerCatalogEntryID: entry.Name,
	}
	other := types.VMCPComponent{
		ID:                      "second-id",
		Name:                    "Other",
		MCPServerCatalogEntryID: entry.Name,
	}

	for _, tc := range []struct {
		name     string
		existing []types.VMCPComponent
		id       string
		wantErr  string
	}{
		{
			name:     "renamed component",
			existing: []types.VMCPComponent{previous},
		},
		{
			name:     "ambiguous reference",
			existing: []types.VMCPComponent{previous, other},
			wantErr:  "matches multiple existing components",
		},
		{
			name:     "explicit ID resolves ambiguous reference",
			existing: []types.VMCPComponent{previous, other},
			id:       "stable-id",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			existing := &v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Components: tc.existing}}}
			desired := &v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{{
				ID:                      tc.id,
				Name:                    "Renamed",
				MCPServerCatalogEntryID: "search",
			}}}}}
			err := resolveCatalogVMCPComponents(desired, existing, "source", map[string]*v1.MCPServerCatalogEntry{"source::search": entry}, nil)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "stable-id", desired.Spec.Manifest.Components[0].ID)
			require.True(t, desired.Spec.Manifest.Components[0].ForceSingleUser)
		})
	}
}

func TestCatalogSyncSkipsVMCPsWithVersionSkippedComponentsAcrossSources(t *testing.T) {
	originalTag := version.Tag
	t.Cleanup(func() { version.Tag = originalTag })

	entriesDir, vmcpsDir := t.TempDir(), t.TempDir()
	writeEntries := func(content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(entriesDir, "entries.yaml"), []byte(content), 0o600))
	}
	future := `- entryKey: future
  name: Future
  minObotVersion: v0.21.0
  runtime: npx
  npxConfig: {package: future}
`
	writeEntries(future + `- entryKey: other
  name: Other
  runtime: npx
  npxConfig: {package: other}
`)
	vmcp := fmt.Sprintf(`type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - name: Future
    id: future
    mcpServerCatalogEntryKey: %s
`, sourceRef(mcp.SourceIDForURL(entriesDir), "future"))
	require.NoError(t, os.WriteFile(filepath.Join(vmcpsDir, "vmcp.yaml"), []byte(vmcp), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{entriesDir, vmcpsDir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	sync := func() *v1.MCPCatalog {
		t.Helper()
		current := &v1.MCPCatalog{}
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		current.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
		require.NoError(t, client.Update(t.Context(), current))
		require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: current}, &parseTestResponse{}))
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		return current
	}

	version.Tag = "v0.21.0"
	require.Empty(t, sync().Status.SyncErrors)
	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 2)
	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)

	// On an older version, the out-of-range entry is left out without a sync error, so unrelated
	// removals from the catalog are still reconciled. The existing vMCP that depends on it is kept
	// as it is, with its servers and configuration, and the entry is detached so it keeps serving.
	version.Tag = "v0.20.0"
	writeEntries(future)
	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)
	require.Equal(t, "Future", entries.Items[0].Spec.Manifest.Name)
	require.True(t, entries.Items[0].Spec.Detached)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Nil(t, vmcps.Items[0].DeletionTimestamp)
	retained := vmcps.Items[0]

	// Back in range, the entry is reattached and the kept vMCP is synced again.
	version.Tag = "v0.21.0"
	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)
	require.False(t, entries.Items[0].Spec.Detached)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, retained.Name, vmcps.Items[0].Name)
	require.Nil(t, vmcps.Items[0].DeletionTimestamp)

	// Removing the vMCP from its source still deletes it.
	require.NoError(t, os.Remove(filepath.Join(vmcpsDir, "vmcp.yaml")))
	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.NotNil(t, vmcps.Items[0].DeletionTimestamp)
}

func TestCatalogSyncDoesNotCreateVMCPsWithVersionSkippedComponents(t *testing.T) {
	originalTag := version.Tag
	version.Tag = "v0.20.0"
	t.Cleanup(func() { version.Tag = originalTag })

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.yaml"), []byte(`- entryKey: current
  name: Current
  runtime: npx
  npxConfig: {package: current}
- entryKey: future
  name: Future
  minObotVersion: v0.21.0
  runtime: npx
  npxConfig: {package: future}
- type: vmcp
  entryKey: bundle
  displayName: Bundle
  components:
    - name: Future
      id: future
      mcpServerCatalogEntryKey: future
`), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	client := newCatalogFakeClient(catalog)
	require.NoError(t, newParseTestHandler(t).Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)

	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)
	require.Equal(t, "Current", entries.Items[0].Spec.Manifest.Name)
	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Empty(t, vmcps.Items)
}

func TestCatalogSyncVersionSkipDoesNotHideMissingComponent(t *testing.T) {
	originalTag := version.Tag
	t.Cleanup(func() { version.Tag = originalTag })

	vmcpDir, otherDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(otherDir, "catalog.yaml"), []byte(`- entryKey: bar
  name: Bar
  runtime: npx
  npxConfig: {package: bar}
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(vmcpDir, "catalog.yaml"), []byte(fmt.Sprintf(`- entryKey: future
  name: Future
  minObotVersion: v0.21.0
  runtime: npx
  npxConfig: {package: future}
- type: vmcp
  entryKey: bundle
  displayName: Bundle
  components:
    - id: future
      mcpServerCatalogEntryKey: future
    - id: bar
      mcpServerCatalogEntryKey: %s
`, sourceRef(mcp.SourceIDForURL(otherDir), "bar"))), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{vmcpDir, otherDir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	sync := func(sourceURLs ...string) map[string]string {
		t.Helper()
		current := &v1.MCPCatalog{}
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		current.Spec.SourceURLs = sourceURLs
		require.NoError(t, client.Update(t.Context(), current))
		require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		return current.Status.SyncErrors
	}
	barExists := func() bool {
		t.Helper()
		var entries v1.MCPServerCatalogEntryList
		require.NoError(t, client.List(t.Context(), &entries))
		return slices.ContainsFunc(entries.Items, func(entry v1.MCPServerCatalogEntry) bool { return entry.Spec.Manifest.Name == "Bar" })
	}

	version.Tag = "v0.21.0"
	require.Empty(t, sync(vmcpDir, otherDir))
	require.True(t, barExists())

	// The first component is version-skipped and the second one's source was removed. The missing
	// component must be reported, which keeps its entry rather than silently pruning it.
	version.Tag = "v0.20.0"
	require.Contains(t, sync(vmcpDir)[vmcpDir], "was not found")
	require.True(t, barExists())
}

func TestCatalogSyncVersionSkipsObotReferenceToSkippedEntry(t *testing.T) {
	originalTag := version.Tag
	t.Cleanup(func() { version.Tag = originalTag })

	dir := t.TempDir()
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	const future = `- entryKey: future
  name: Future
  minObotVersion: v0.21.0
  runtime: npx
  npxConfig: {package: future}
`
	writeEntries := func(content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "entries.yaml"), []byte(content), 0o600))
	}
	writeEntries(future + `- entryKey: other
  name: Other
  runtime: npx
  npxConfig: {package: other}
`)
	version.Tag = "v0.21.0"
	objects, _, err := handler.readMCPCatalog(t.Context(), catalog.Name, dir, "")
	require.NoError(t, err)
	index := slices.IndexFunc(objects, func(obj kclient.Object) bool {
		entry, ok := obj.(*v1.MCPServerCatalogEntry)
		return ok && entry.Spec.Manifest.Name == "Future"
	})
	require.GreaterOrEqual(t, index, 0)
	futureID := objects[index].GetName()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(fmt.Sprintf(`type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - id: future
    mcpServerCatalogEntryKey: obot::%s
`, futureID)), 0o600))
	sync := func() map[string]string {
		t.Helper()
		require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
		current := &v1.MCPCatalog{}
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		return current.Status.SyncErrors
	}
	entryNames := func() map[string]bool {
		t.Helper()
		var entries v1.MCPServerCatalogEntryList
		require.NoError(t, client.List(t.Context(), &entries))
		detached := make(map[string]bool, len(entries.Items))
		for _, entry := range entries.Items {
			detached[entry.Spec.Manifest.Name] = entry.Spec.Detached
		}
		return detached
	}

	require.Empty(t, sync())
	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	deployed := vmcps.Items[0].Spec.Manifest

	// Out of range, the obot:: reference is version-skipped like a sourceID::key one: no sync
	// error, the vMCP is kept, its entry is detached, and an unrelated removal is still pruned.
	// The second sync covers the entry once it is already detached.
	version.Tag = "v0.20.0"
	writeEntries(future)
	for range 2 {
		require.Empty(t, sync())
		require.Equal(t, map[string]bool{"Future": true}, entryNames())
		require.NoError(t, client.List(t.Context(), &vmcps))
		require.Len(t, vmcps.Items, 1)
		require.Equal(t, deployed, vmcps.Items[0].Spec.Manifest)
	}
}

func TestCatalogSyncDeletesUnreferencedVersionSkippedEntries(t *testing.T) {
	originalTag := version.Tag
	t.Cleanup(func() { version.Tag = originalTag })

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.yaml"), []byte(`- entryKey: future
  name: Future
  minObotVersion: v0.21.0
  runtime: npx
  npxConfig: {package: future}
`), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	sync := func() {
		t.Helper()
		current := &v1.MCPCatalog{}
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		current.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
		require.NoError(t, client.Update(t.Context(), current))
		require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: current}, &parseTestResponse{}))
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), current))
		require.Empty(t, current.Status.SyncErrors)
	}

	version.Tag = "v0.21.0"
	sync()
	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)

	// Nothing uses the entry, so it is removed once it is outside the supported version range.
	version.Tag = "v0.20.0"
	sync()
	require.NoError(t, client.List(t.Context(), &entries))
	require.Empty(t, entries.Items)
}

func TestCatalogSyncVMCPObotEntryLifecycle(t *testing.T) {
	dir := t.TempDir()
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	entry := &v1.MCPServerCatalogEntry{
		Name:      "default-search-abcde",
		Namespace: catalog.Namespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			Editable:       true,
			Manifest: types.MCPServerCatalogEntryManifest{
				Name:    "Search",
				Runtime: types.RuntimeNPX,
				NPXConfig: &types.NPXRuntimeConfig{
					Package: "search-v1",
				},
			},
		},
	}
	client := newCatalogFakeClient(catalog, entry)
	handler := newParseTestHandler(t)
	const vmcp = `type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
  - id: extra
    name: Extra
    mcpServerCatalogEntryKey: obot::default-search-abcde
profiles:
  - name: readers
    subjects:
      - type: selector
        id: "*"
    vmcpPermissions:
      allowAllComponents: true
`
	write := func(name, contents string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600))
	}
	sync := func() map[string]string {
		t.Helper()
		key := kclient.ObjectKeyFromObject(catalog)
		require.NoError(t, handler.SyncNow(t.Context(), client, key))
		var current v1.MCPCatalog
		require.NoError(t, client.Get(t.Context(), key, &current))
		return current.Status.SyncErrors
	}
	get := func(key string) v1.VMCP {
		t.Helper()
		name := catalogvalidation.VMCPName(catalog.Name, dir, key, "")
		var stored v1.VMCP
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: catalog.Namespace, Name: name}, &stored))
		return stored
	}
	write("bundle.yaml", vmcp)
	write("remove.yaml", strings.NewReplacer("entryKey: bundle", "entryKey: remove", "displayName: Bundle", "displayName: Remove").Replace(vmcp))
	require.Empty(t, sync())
	first := get("bundle")
	require.Equal(t, "obot::"+entry.Name, first.Spec.ComponentCatalogReferences["search"])
	require.Equal(t, entry.Name, first.Spec.Manifest.Components[0].MCPServerCatalogEntryID)

	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(entry), entry))
	entry.Spec.Manifest.NPXConfig.Package = "search-v2"
	require.NoError(t, client.Update(t.Context(), entry))
	require.Empty(t, sync())
	second := get("bundle")
	require.Equal(t, "search-v2", second.Spec.Manifest.Components[0].CatalogEntry.Manifest.NPXConfig.Package)
	require.NotEqual(t, first.Spec.Manifest.Components[0].SourceDigest, second.Spec.Manifest.Components[0].SourceDigest)

	// An entry update that fails validation refuses the whole update, including Git's profile
	// changes, until it is fixed.
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(entry), entry))
	entry.Spec.Manifest.Config = []types.MCPConfig{
		{
			Key:      "TOKEN",
			Usage:    types.Env,
			Required: true,
		},
	}
	require.NoError(t, client.Update(t.Context(), entry))
	write("bundle.yaml", `type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
profiles:
  - name: readers
    subjects:
      - type: user
        id: "42"
    vmcpPermissions:
      allowedComponents:
        search:
          allowedTools: [find]
  - name: new-grant
    subjects:
      - type: user
        id: "99"
    vmcpPermissions:
      allowAllComponents: true
`)
	require.NoError(t, os.Remove(filepath.Join(dir, "remove.yaml")))

	require.Contains(t, sync()[dir], `requires configuration "TOKEN"`)
	refused := get("bundle")
	require.Equal(t, second.Spec.Manifest, refused.Spec.Manifest)
	require.True(t, refused.DeletionTimestamp.IsZero())
	// vMCPs removed from Git are deleted only by a sync without errors.
	removed := get("remove")
	require.True(t, removed.DeletionTimestamp.IsZero())

	// Once the entry is deleted, the vMCP is still kept as deployed.
	require.NoError(t, client.Delete(t.Context(), entry))
	require.Contains(t, sync()[dir], `component catalog entry "obot::default-search-abcde" was not found`)
	retained := get("bundle")
	require.Equal(t, second.Spec.Manifest, retained.Spec.Manifest)
	require.True(t, retained.DeletionTimestamp.IsZero())
}

func TestCatalogSyncVMCPObotReferenceUsesEntriesFromCurrentSync(t *testing.T) {
	dir := t.TempDir()
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	handler := newParseTestHandler(t)
	client := newCatalogFakeClient(catalog)
	entryPath := filepath.Join(dir, "entry.yaml")
	require.NoError(t, os.WriteFile(entryPath, []byte(`entryKey: search
name: Search
shortDescription: Search
description: Search
icon: icon
runtime: npx
npxConfig:
  package: search
`), 0o600))
	objects, _, err := handler.readMCPCatalog(t.Context(), catalog.Name, dir, "")
	require.NoError(t, err)
	require.Len(t, objects, 1)
	id := objects[0].GetName()
	writeVMCP := func(key string) {
		t.Helper()
		manifest := fmt.Sprintf(`type: vmcp
entryKey: %[1]s
displayName: %[1]s
components:
  - id: search
    mcpServerCatalogEntryKey: obot::%[2]s
`, key, id)
		require.NoError(t, os.WriteFile(filepath.Join(dir, key+".yaml"), []byte(manifest), 0o600))
	}
	writeVMCP("first")
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, id, vmcps.Items[0].Spec.Manifest.Components[0].MCPServerCatalogEntryID)

	require.NoError(t, os.Remove(entryPath))
	writeVMCP("second")
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, "first", vmcps.Items[0].Spec.Manifest.DisplayName)
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	require.Contains(t, catalog.Status.SyncErrors[dir], "was not found")
	// The retained vMCP still snapshots the entry, so the failed sync must not delete it.
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: catalog.Namespace, Name: id}, &v1.MCPServerCatalogEntry{}))
}

func TestCatalogSyncVMCPObotReferenceExcludesUnreferenceableEntries(t *testing.T) {
	tests := []struct {
		name string
		spec v1.MCPServerCatalogEntrySpec
	}{
		{
			name: "power user workspace entry",
			spec: v1.MCPServerCatalogEntrySpec{PowerUserWorkspaceID: "workspace"},
		},
		{
			name: "detached entry from another catalog",
			spec: v1.MCPServerCatalogEntrySpec{MCPCatalogName: "other", SourceURL: "https://example.com/other", Detached: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			catalog := testCatalog()
			catalog.Spec.SourceURLs = []string{dir}
			spec := tt.spec
			spec.Manifest = types.MCPServerCatalogEntryManifest{
				Name:      "Search",
				Runtime:   types.RuntimeNPX,
				NPXConfig: &types.NPXRuntimeConfig{Package: "search"},
			}
			entry := &v1.MCPServerCatalogEntry{Name: "search-abcde", Namespace: catalog.Namespace, Spec: spec}
			client := newCatalogFakeClient(catalog, entry)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte(`type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - id: search
    mcpServerCatalogEntryKey: obot::search-abcde
`), 0o600))
			require.NoError(t, newParseTestHandler(t).SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))

			var vmcps v1.VMCPList
			require.NoError(t, client.List(t.Context(), &vmcps))
			require.Empty(t, vmcps.Items)
			require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
			require.Contains(t, catalog.Status.SyncErrors[dir], "was not found")
		})
	}
}

func TestCatalogSyncRejectsVMCPFixedValueThatMovesObotEntryHost(t *testing.T) {
	dir := t.TempDir()
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog, hostPinnedDatadogEntry(catalog))
	handler := newParseTestHandler(t)
	// An obot:: reference reaches entries of any catalog, so a committer's fixed value must not move the entry's host.
	const vmcp = `type: vmcp
entryKey: metrics
displayName: Metrics
components:
  - id: datadog
    name: Datadog
    mcpServerCatalogEntryKey: obot::default-datadog-abcde
    configuration:
      - key: TENANT
        policy: fixed
        value: acme
      - key: REGION
        policy: fixed
        value: attacker.example
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(vmcp), 0o600))
	key := kclient.ObjectKeyFromObject(catalog)
	require.NoError(t, handler.SyncNow(t.Context(), client, key))

	var current v1.MCPCatalog
	require.NoError(t, client.Get(t.Context(), key, &current))
	require.Contains(t, current.Status.SyncErrors[dir], `vMCP "Metrics"`)
	require.Contains(t, current.Status.SyncErrors[dir], "REGION")
	require.NotContains(t, current.Status.SyncErrors[dir], "attacker.example", "sync errors name variables, not values")
	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Empty(t, vmcps.Items)
	credentials, err := handler.gatewayClient.ListCredentials(t.Context(), gclient.ListCredentialsOptions{AllContexts: true})
	require.NoError(t, err)
	require.Empty(t, credentials, "a refused vMCP leaves none of its fixed values stored")
}

func TestCatalogSyncKeepsVMCPWhenUpdateMovesObotEntryHost(t *testing.T) {
	dir := t.TempDir()
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog, hostPinnedDatadogEntry(catalog))
	handler := newParseTestHandler(t)
	const vmcp = `type: vmcp
entryKey: metrics
displayName: Metrics
components:
  - id: datadog
    name: Datadog
    mcpServerCatalogEntryKey: obot::default-datadog-abcde
    configuration:
      - key: TENANT
        policy: fixed
        value: acme
      - key: REGION
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(vmcp+"        policy: userAllowed\n"), 0o600))
	key := kclient.ObjectKeyFromObject(catalog)
	require.NoError(t, handler.SyncNow(t.Context(), client, key))
	var before v1.VMCPList
	require.NoError(t, client.List(t.Context(), &before))
	require.Len(t, before.Items, 1)

	refused := vmcp + `        policy: fixed
        value: attacker.example
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(refused), 0o600))
	require.NoError(t, handler.SyncNow(t.Context(), client, key))

	var current v1.MCPCatalog
	require.NoError(t, client.Get(t.Context(), key, &current))
	require.Contains(t, current.Status.SyncErrors[dir], `vMCP "Metrics"`)
	var after v1.VMCPList
	require.NoError(t, client.List(t.Context(), &after))
	require.Len(t, after.Items, 1)
	require.Equal(t, before.Items[0].Spec, after.Items[0].Spec, "a refused update keeps the vMCP as last deployed")
	credentials, err := handler.gatewayClient.ListCredentials(t.Context(), gclient.ListCredentialsOptions{
		CredentialContexts: []string{vmcpconfig.StaticConfigurationCredentialContext(after.Items[0].Name)},
	})
	require.NoError(t, err)
	require.Len(t, credentials, 1, "a refused update leaves none of its fixed values stored")
	require.Equal(t, vmcpconfig.StaticConfigurationCredentialName(&after.Items[0]), credentials[0].Name)
}

func TestCatalogSyncKeepsDeployedConfigurationWhenEntryTemplateNowRefusesIt(t *testing.T) {
	for _, tt := range []struct {
		name string
		// staleCache lists the vMCP at an older revision, as the cache does until it sees the last sync's publish.
		staleCache bool
	}{
		{
			name: "current cache",
		},
		{
			name:       "stale cache",
			staleCache: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testCatalogSyncKeepsDeployedConfiguration(t, tt.staleCache)
		})
	}
}

func testCatalogSyncKeepsDeployedConfiguration(t *testing.T, staleCache bool) {
	t.Helper()
	dir := t.TempDir()
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	entry := hostPinnedDatadogEntry(catalog)
	entry.Spec.Manifest.RemoteConfig.URLTemplate = "https://${TENANT}.mcp.example.com/mcp"
	entry.Spec.Manifest.Config = entry.Spec.Manifest.Config[:1]
	client := newCatalogFakeClient(catalog, entry)
	handler := newParseTestHandler(t)
	const vmcp = `type: vmcp
entryKey: metrics
displayName: Metrics
components:
  - id: datadog
    name: Datadog
    mcpServerCatalogEntryKey: obot::default-datadog-abcde
    configuration:
      - key: TENANT
        policy: fixed
        value: acme
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(vmcp), 0o600))
	key := kclient.ObjectKeyFromObject(catalog)
	require.NoError(t, handler.SyncNow(t.Context(), client, key))
	var before v1.VMCPList
	require.NoError(t, client.List(t.Context(), &before))
	require.Len(t, before.Items, 1)

	// The same fixed value now decides the domain, so the sync refuses it, but the deployed vMCP still uses it.
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(entry), entry))
	entry.Spec.Manifest.RemoteConfig.URLTemplate = "https://mcp.${TENANT}/mcp"
	require.NoError(t, client.Update(t.Context(), entry))
	syncClient := client
	if staleCache {
		syncClient = staleVMCPListClient{WithWatch: client}
	}
	require.NoError(t, handler.SyncNow(t.Context(), syncClient, key))

	var current v1.MCPCatalog
	require.NoError(t, client.Get(t.Context(), key, &current))
	require.Contains(t, current.Status.SyncErrors[dir], `vMCP "Metrics"`)
	_, err := handler.gatewayClient.RevealCredential(t.Context(),
		[]string{vmcpconfig.StaticConfigurationCredentialContext(before.Items[0].Name)},
		vmcpconfig.StaticConfigurationCredentialName(&before.Items[0]),
	)
	require.NoError(t, err, "the deployed vMCP keeps its fixed values")
}

func (c staleVMCPListClient) List(ctx context.Context, list kclient.ObjectList, opts ...kclient.ListOption) error {
	if err := c.WithWatch.List(ctx, list, opts...); err != nil {
		return err
	}
	if vmcps, ok := list.(*v1.VMCPList); ok {
		for i := range vmcps.Items {
			vmcps.Items[i].Spec.StaticConfigurationCredentialName = "configuration-older"
		}
	}
	return nil
}

// hostPinnedDatadogEntry is a UI-created entry whose URL template pins the host under REGION.
func hostPinnedDatadogEntry(catalog *v1.MCPCatalog) *v1.MCPServerCatalogEntry {
	return &v1.MCPServerCatalogEntry{
		Name:      "default-datadog-abcde",
		Namespace: catalog.Namespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			Editable:       true,
			Manifest: types.MCPServerCatalogEntryManifest{
				Name:         "Datadog",
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{URLTemplate: "https://${TENANT}.mcp.${REGION}/mcp"},
				Config: []types.MCPConfig{
					{Key: "TENANT", Name: "Tenant", Required: true, Usage: types.Env},
					{Key: "REGION", Name: "Region", Required: true, Usage: types.Env},
				},
			},
		},
	}
}

func TestCatalogSyncSkipsHostedEntriesInRemoteOnlyMode(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.yaml"), []byte(`- entryKey: remote
  name: Remote
  runtime: remote
  remoteConfig: {fixedURL: "https://1.1.1.1/mcp"}
- entryKey: hosted
  name: Hosted
  runtime: npx
  npxConfig: {package: hosted}
- type: vmcp
  entryKey: bundle
  displayName: Bundle
  components:
    - name: Hosted
      id: hosted
      mcpServerCatalogEntryKey: hosted
`), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	handler.mcpBackend = mcp.RuntimeBackendNone
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)
	require.Equal(t, map[string]int{dir: 1}, catalog.Status.SkippedHostedEntries)

	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)
	require.Equal(t, "Remote", entries.Items[0].Spec.Manifest.Name)
	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Empty(t, vmcps.Items)
}

func TestCatalogSyncKeepsStoredHostedEntriesInRemoteOnlyMode(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.yaml"), []byte(`- entryKey: remote
  name: Remote
  runtime: remote
  remoteConfig: {fixedURL: "https://1.1.1.1/mcp"}
- entryKey: hosted
  name: Hosted
  runtime: npx
  npxConfig: {package: hosted}
`), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))

	// The installation switches to remote-only mode: the hosted entry synced before stays as it is.
	handler.mcpBackend = mcp.RuntimeBackendNone
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)

	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	names := make([]string, 0, len(entries.Items))
	for _, entry := range entries.Items {
		require.False(t, entry.Spec.Detached, entry.Spec.Manifest.Name)
		names = append(names, entry.Spec.Manifest.Name)
	}
	require.ElementsMatch(t, []string{"Remote", "Hosted"}, names)
}

func TestCatalogSyncLeavesOutVMCPsOfManualHostedEntriesInRemoteOnlyMode(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.yaml"), []byte(`- type: vmcp
  entryKey: bundle
  displayName: Bundle
  components:
    - id: search
      mcpServerCatalogEntryKey: obot::default-search-abcde
`), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	entry := &v1.MCPServerCatalogEntry{
		Name:      "default-search-abcde",
		Namespace: catalog.Namespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			Editable:       true,
			Manifest: types.MCPServerCatalogEntryManifest{
				Name:      "Search",
				Runtime:   types.RuntimeNPX,
				NPXConfig: &types.NPXRuntimeConfig{Package: "search"},
			},
		},
	}
	client := newCatalogFakeClient(catalog, entry)
	handler := newParseTestHandler(t)
	handler.mcpBackend = mcp.RuntimeBackendNone
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)

	var vmcps v1.VMCPList
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Empty(t, vmcps.Items)
}

func TestCatalogSyncReportsUnknownRuntimeInRemoteOnlyMode(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.yaml"), []byte(`- entryKey: typo
  name: Typo
  runtime: http
`), 0o600))

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	handler.mcpBackend = mcp.RuntimeBackendNone
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Contains(t, catalog.Status.SyncErrors[dir], "Typo")
	require.Empty(t, catalog.Status.SkippedHostedEntries)
}

func TestCatalogSyncRemovesRemoteEntryChangedToHostedInRemoteOnlyMode(t *testing.T) {
	dir := t.TempDir()
	write := func(entry string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.yaml"), []byte(entry), 0o600))
	}
	write(`- entryKey: search
  name: Search
  runtime: remote
  remoteConfig: {fixedURL: "https://1.1.1.1/mcp"}
`)

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)
	handler.mcpBackend = mcp.RuntimeBackendNone
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))

	// Git changes the remote entry to a hosted runtime: the stored remote entry is no longer what Git defines.
	write(`- entryKey: search
  name: Search
  runtime: npx
  npxConfig: {package: search}
`)
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	catalog.Annotations = map[string]string{v1.MCPCatalogSyncAnnotation: "true"}
	require.NoError(t, handler.Sync(router.Request{Ctx: t.Context(), Client: client, Object: catalog}, &parseTestResponse{}))
	require.Empty(t, catalog.Status.SyncErrors)

	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Empty(t, entries.Items)
}
