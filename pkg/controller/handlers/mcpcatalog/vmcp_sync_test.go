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
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	catalogvalidation "github.com/obot-platform/obot/pkg/mcpcatalog"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/version"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// Fail only the vMCP apply, after credential preparation has completed.
type vmcpApplyFailureClient struct {
	kclient.WithWatch
	failName string
}

// obotEntryVMCPFixture syncs a vMCP whose only component references an Obot-managed entry.
type obotEntryVMCPFixture struct {
	dir     string
	catalog *v1.MCPCatalog
	entry   *v1.MCPServerCatalogEntry
	client  kclient.WithWatch
	handler *Handler
	db      *gorm.DB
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
	// The invalid replacement would remove the old component if a fallback adopted it.
	vmcpPath := filepath.Join(dir, "vmcp.yaml")
	invalid := strings.NewReplacer("original-component", "replacement", "mcpServerCatalogEntryKey: search", "mcpServerCatalogEntryKey: missing").Replace(vmcp)
	require.NoError(t, os.WriteFile(vmcpPath, []byte(invalid), 0o600))
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
	var orphan v1.VMCP
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(migrated), &orphan))
	require.Equal(t, new(false), orphan.Spec.Adopted)
	require.False(t, catalogOwnsVMCP(&orphan, catalog.Name))
	require.NoError(t, os.Remove(vmcpPath))
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(migrated), &orphan))
	require.True(t, orphan.DeletionTimestamp.IsZero())
	require.NoError(t, os.WriteFile(vmcpPath, []byte(vmcp), 0o600))
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	catalog.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
	require.NoError(t, client.Update(t.Context(), catalog))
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
			_, err := resolveCatalogVMCPComponents(desired, existing, "source", map[string]*v1.MCPServerCatalogEntry{"source::search": entry}, nil)
			require.NoError(t, err)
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
			_, err := resolveCatalogVMCPComponents(desired, existing, "source", map[string]*v1.MCPServerCatalogEntry{"source::search": entry}, nil)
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
profiles:
  - name: readers
    subjects:
      - type: selector
        id: "*"
    vmcpPermissions:
      allowAllComponents: true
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
	// with its servers, configuration and snapshots, and the entry is detached so it keeps serving.
	// Git's other changes in the same sync still apply while the component keeps its deployed snapshot.
	version.Tag = "v0.20.0"
	writeEntries(future)
	deployed := vmcps.Items[0].Spec.Manifest
	require.NoError(t, os.WriteFile(filepath.Join(vmcpsDir, "vmcp.yaml"), []byte(strings.Replace(vmcp, `type: selector
        id: "*"`, `type: user
        id: "42"`, 1)), 0o600))
	require.Empty(t, sync().Status.SyncErrors)
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)
	require.Equal(t, "Future", entries.Items[0].Spec.Manifest.Name)
	require.True(t, entries.Items[0].Spec.Detached)
	require.NoError(t, client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Nil(t, vmcps.Items[0].DeletionTimestamp)
	require.Equal(t, deployed.Components, vmcps.Items[0].Spec.Manifest.Components)
	require.Len(t, vmcps.Items[0].Spec.Manifest.Profiles, 1)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, vmcps.Items[0].Spec.Manifest.Profiles[0].Subjects)
	require.Contains(t, vmcps.Items[0].Spec.ComponentUpdateErrors["future"], "outside the supported Obot version range")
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
	require.Empty(t, vmcps.Items[0].Spec.ComponentUpdateErrors)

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

func TestCatalogSyncNewVersionSkippedComponentDoesNotHideKeptSnapshot(t *testing.T) {
	originalTag := version.Tag
	t.Cleanup(func() { version.Tag = originalTag })

	vmcpDir, otherDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(otherDir, "catalog.yaml"), []byte(`- entryKey: bar
  name: Bar
  runtime: npx
  npxConfig: {package: bar}
`), 0o600))
	writeVMCP := func(extra string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(vmcpDir, "catalog.yaml"), []byte(fmt.Sprintf(`- entryKey: future
  name: Future
  minObotVersion: v0.21.0
  runtime: npx
  npxConfig: {package: future}
- type: vmcp
  entryKey: bundle
  displayName: Bundle
  components:
    - id: bar
      mcpServerCatalogEntryKey: %s
%s`, sourceRef(mcp.SourceIDForURL(otherDir), "bar"), extra)), 0o600))
	}
	catalog := testCatalog()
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

	version.Tag = "v0.20.0"
	writeVMCP("")
	require.Empty(t, sync(vmcpDir, otherDir))

	// Bar's source is removed while a new, version-skipped component is added. The skip must not
	// hide that Bar is missing, or pruning would delete the entry the deployed snapshot uses.
	writeVMCP(`    - id: future
      mcpServerCatalogEntryKey: future
`)
	require.Contains(t, sync(vmcpDir)[vmcpDir], "was not found")
	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.True(t, slices.ContainsFunc(entries.Items, func(entry v1.MCPServerCatalogEntry) bool { return entry.Spec.Manifest.Name == "Bar" }))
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

	// An entry update that fails validation keeps the component's deployed snapshot, and the
	// rest of the Git definition applies.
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

	// Competing definitions cannot establish which profile changes were intended.
	write("duplicate.yaml", vmcp)
	require.Contains(t, sync()[dir], "duplicate vMCP source entry key")
	duplicate := get("bundle")
	require.Equal(t, second.Spec.Manifest, duplicate.Spec.Manifest)
	require.NoError(t, os.Remove(filepath.Join(dir, "duplicate.yaml")))

	// The incomplete read refuses removing the extra component, but Git's access still applies.
	write("incomplete.yaml", "invalid: [")
	require.NotEmpty(t, sync()[dir])
	incomplete := get("bundle")
	require.Equal(t, second.Spec.Manifest.Components, incomplete.Spec.Manifest.Components)
	require.Len(t, incomplete.Spec.Manifest.Profiles, 2)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, incomplete.Spec.Manifest.Profiles[0].Subjects)
	require.Equal(t, []string{"find"}, incomplete.Spec.Manifest.Profiles[0].Permissions.AllowedComponents["search"].AllowedTools)
	removed := get("remove")
	require.True(t, removed.DeletionTimestamp.IsZero())

	require.NoError(t, os.Remove(filepath.Join(dir, "incomplete.yaml")))
	require.Contains(t, sync()[dir], "required configuration")
	applied := get("bundle")
	require.Equal(t, second.Spec.Manifest.Components[:1], applied.Spec.Manifest.Components)
	require.Len(t, applied.Spec.Manifest.Profiles, 2)
	require.Equal(t, "new-grant", applied.Spec.Manifest.Profiles[1].Name)
	require.Contains(t, applied.Spec.ComponentUpdateErrors["search"], "required configuration")
	removed = get("remove")
	require.False(t, removed.DeletionTimestamp.IsZero())

	// Once the entry is deleted, its component keeps the deployed snapshot and Git's other changes apply.
	require.NoError(t, client.Delete(t.Context(), entry))
	require.Contains(t, sync()[dir], "was not found")
	retained := get("bundle")
	require.Equal(t, second.Spec.Manifest.Components[:1], retained.Spec.Manifest.Components)
	require.Len(t, retained.Spec.Manifest.Profiles, 2)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, retained.Spec.Manifest.Profiles[0].Subjects)
	require.Equal(t, []string{"find"}, retained.Spec.Manifest.Profiles[0].Permissions.AllowedComponents["search"].AllowedTools)
	require.Equal(t, "new-grant", retained.Spec.Manifest.Profiles[1].Name)
	require.True(t, retained.DeletionTimestamp.IsZero())
}

func newObotEntryVMCPFixture(t *testing.T) *obotEntryVMCPFixture {
	t.Helper()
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
				Name:      "Search",
				Runtime:   types.RuntimeNPX,
				NPXConfig: &types.NPXRuntimeConfig{Package: "search-v1"},
			},
		},
	}
	handler, db := newParseTestHandlerWithDB(t)
	f := &obotEntryVMCPFixture{
		dir:     dir,
		catalog: catalog,
		entry:   entry,
		client:  newCatalogFakeClient(catalog, entry),
		handler: handler,
		db:      db,
	}
	f.write(t, `components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
profiles:
  - name: readers
    subjects:
      - type: selector
        id: "*"
    vmcpPermissions:
      allowAllComponents: true
`)
	require.Empty(t, f.sync(t))
	return f
}

// write replaces the vMCP definition; body holds everything after displayName.
func (f *obotEntryVMCPFixture) write(t *testing.T, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "bundle.yaml"), []byte("type: vmcp\nentryKey: bundle\ndisplayName: Bundle\n"+body), 0o600))
}

func (f *obotEntryVMCPFixture) sync(t *testing.T) string {
	t.Helper()
	key := kclient.ObjectKeyFromObject(f.catalog)
	require.NoError(t, f.handler.SyncNow(t.Context(), f.client, key))
	var current v1.MCPCatalog
	require.NoError(t, f.client.Get(t.Context(), key, &current))
	return current.Status.SyncErrors[f.dir]
}

func (f *obotEntryVMCPFixture) vmcp(t *testing.T) v1.VMCP {
	t.Helper()
	var stored v1.VMCP
	name := catalogvalidation.VMCPName(f.catalog.Name, f.dir, "bundle", "")
	require.NoError(t, f.client.Get(t.Context(), kclient.ObjectKey{Namespace: f.catalog.Namespace, Name: name}, &stored))
	return stored
}

func TestCatalogSyncKeepsDeployedSnapshotForUnresolvedComponent(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	deployed := f.vmcp(t)

	// The deleted entry's component keeps its snapshot; the rest of the Git definition applies.
	require.NoError(t, f.client.Delete(t.Context(), f.entry))
	f.write(t, `description: updated
components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
profiles:
  - name: readers
    subjects:
      - type: user
        id: "42"
    vmcpPermissions:
      allowAllComponents: true
  - name: writers
    subjects:
      - type: user
        id: "99"
    vmcpPermissions:
      allowAllComponents: true
`)
	require.Contains(t, f.sync(t), `component catalog entry "obot::default-search-abcde" was not found`)
	got := f.vmcp(t)
	require.Equal(t, deployed.Spec.Manifest.Components, got.Spec.Manifest.Components)
	require.Equal(t, "updated", got.Spec.Manifest.Description)
	require.Len(t, got.Spec.Manifest.Profiles, 2)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, got.Spec.Manifest.Profiles[0].Subjects)
	require.Equal(t, "writers", got.Spec.Manifest.Profiles[1].Name)
	require.Contains(t, got.Spec.ComponentUpdateErrors["search"], `component catalog entry "obot::default-search-abcde" was not found`)
}

func TestCatalogSyncClearsComponentUpdateErrors(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	recreated := f.entry.DeepCopy()
	recreated.ResourceVersion = ""

	require.NoError(t, f.client.Delete(t.Context(), f.entry))
	require.NotEmpty(t, f.sync(t))
	require.NotEmpty(t, f.vmcp(t).Spec.ComponentUpdateErrors["search"])

	// Once the component catches up, the next sync no longer reports it.
	require.NoError(t, f.client.Create(t.Context(), recreated))
	require.Empty(t, f.sync(t))
	require.Empty(t, f.vmcp(t).Spec.ComponentUpdateErrors)
}

func TestCatalogSyncSnapshotFallbackDoesNotHideGitErrors(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	deployed := f.vmcp(t)

	require.NoError(t, f.client.Get(t.Context(), kclient.ObjectKeyFromObject(f.entry), f.entry))
	f.entry.Spec.Manifest.Config = []types.MCPConfig{
		{
			Key:      "TOKEN",
			Usage:    types.Env,
			Required: true,
		},
	}
	require.NoError(t, f.client.Update(t.Context(), f.entry))
	f.write(t, `components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
profiles:
  - name: readers
    subjects:
      - type: user
        id: "42"
    vmcpPermissions:
      allowedComponents:
        missing: {}
`)
	errs := f.sync(t)
	require.Contains(t, errs, "required configuration")
	require.Contains(t, errs, `unknown tool component "missing"`)
	// The update is refused, but Git's access applies; its grant to a component that is not
	// deployed grants nothing.
	got := f.vmcp(t)
	require.Equal(t, deployed.Spec.Manifest.Components, got.Spec.Manifest.Components)
	require.Len(t, got.Spec.Manifest.Profiles, 1)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, got.Spec.Manifest.Profiles[0].Subjects)
	require.Empty(t, got.Spec.Manifest.Profiles[0].Permissions.AllowedComponents)
}

func TestCatalogSyncDoesNotKeepSnapshotOnConfigurationStorageError(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	deployed := f.vmcp(t)

	// The entry update is valid; only reading the stored configuration fails. Keeping the
	// deployed snapshot would drop a valid update and blame the entry.
	require.NoError(t, f.client.Get(t.Context(), kclient.ObjectKeyFromObject(f.entry), f.entry))
	f.entry.Spec.Manifest.NPXConfig.Package = "search-v2"
	require.NoError(t, f.client.Update(t.Context(), f.entry))
	require.NoError(t, f.db.Migrator().DropTable(&gatewaytypes.Credential{}))

	errs := f.sync(t)
	require.Contains(t, errs, "failed to read configuration")
	require.NotContains(t, errs, "with deployed component snapshots")
	require.NotContains(t, errs, "kept a deployed component snapshot")
	require.Equal(t, deployed.Spec.Manifest, f.vmcp(t).Spec.Manifest)
}

func TestDeployedSnapshotFallbackIgnoresLegacyDigests(t *testing.T) {
	snapshot := func(pkg string) types.MCPServerCatalogEntrySnapshot {
		// A description makes the legacy whole-snapshot digest differ from the current one.
		return types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{
			Name:        "Search",
			Description: "Searches documents",
			Runtime:     types.RuntimeNPX,
			NPXConfig:   &types.NPXRuntimeConfig{Package: pkg},
		}}
	}
	unchanged, before, after := snapshot("unchanged"), snapshot("v1"), snapshot("v2")
	existing := &v1.VMCP{Spec: v1.VMCPSpec{
		Manifest: types.VMCPManifest{Components: []types.VMCPComponent{
			{
				ID:           "legacy",
				CatalogEntry: unchanged,
				SourceDigest: vmcpconfig.LegacySourceDigests(unchanged)[1],
			},
			{
				ID:           "changed",
				CatalogEntry: before,
				SourceDigest: vmcpconfig.SourceDigest(before),
			},
		}},
		ComponentCatalogReferences: map[string]string{"legacy": "src::legacy", "changed": "src::changed"},
	}}
	resolved := &v1.VMCP{Spec: v1.VMCPSpec{
		Manifest: types.VMCPManifest{Components: []types.VMCPComponent{
			{
				ID:            "legacy",
				CatalogEntry:  unchanged,
				SourceDigest:  vmcpconfig.SourceDigest(unchanged),
				ToolOverrides: []types.ToolOverride{{Name: "find", Enabled: true}},
			},
			{
				ID:           "changed",
				CatalogEntry: after,
				SourceDigest: vmcpconfig.SourceDigest(after),
			},
		}},
		ComponentCatalogReferences: existing.Spec.ComponentCatalogReferences,
	}}

	// The fallback changes resolved in place, so compare with the component as resolved.
	legacy := resolved.Spec.Manifest.Components[0]
	fallback, reverted := deployedSnapshotFallback(resolved, existing)
	require.NotNil(t, fallback)
	require.Equal(t, []string{"changed"}, reverted)
	require.Equal(t, legacy, fallback.Spec.Manifest.Components[0])
	require.Equal(t, existing.Spec.Manifest.Components[1], fallback.Spec.Manifest.Components[1])
}

func TestCatalogSyncAppliesGitProfilesWhenUpdateRefused(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	deployed := f.vmcp(t)

	// One push revokes access and adds a component whose entry key has a typo. The update is
	// refused, but the revocation applies to the deployed vMCP. A grant to the component that was
	// never deployed grants nothing.
	f.write(t, `components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
  - id: extra
    name: Extra
    mcpServerCatalogEntryKey: obot::default-serch-abcde
profiles:
  - name: readers
    subjects:
      - type: user
        id: "42"
    vmcpPermissions:
      allowedComponents:
        search: {}
        extra: {}
`)
	require.Contains(t, f.sync(t), "default-serch-abcde")
	got := f.vmcp(t)
	require.Equal(t, deployed.Spec.Manifest.Components, got.Spec.Manifest.Components)
	require.Len(t, got.Spec.Manifest.Profiles, 1)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, got.Spec.Manifest.Profiles[0].Subjects)
	require.Equal(t, map[string]types.VMCPComponentSet{"search": {}}, got.Spec.Manifest.Profiles[0].Permissions.AllowedComponents)
}

func TestCatalogSyncAppliesGitToolAccessToKeptComponent(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	tools := func(fetch bool) string {
		return fmt.Sprintf(`components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
    toolOverrides:
      - name: find
        enabled: true
      - name: fetch
        enabled: %t
profiles:
  - name: readers
    subjects:
      - type: selector
        id: "*"
    vmcpPermissions:
      allowAllComponents: true
`, fetch)
	}
	f.write(t, tools(true))
	require.Empty(t, f.sync(t))
	deployed := f.vmcp(t).Spec.Manifest.Components[0]

	// The entry is deleted, so the component keeps its deployed form, but Git's tool disable applies.
	require.NoError(t, f.client.Delete(t.Context(), f.entry))
	f.write(t, tools(false))
	require.Contains(t, f.sync(t), "was not found")
	got := f.vmcp(t).Spec.Manifest.Components[0]
	require.Equal(t, deployed.SourceDigest, got.SourceDigest)
	require.Equal(t, []types.ToolOverride{{Name: "find", Enabled: true}, {Name: "fetch", Enabled: false}}, got.ToolOverrides)
}

func TestGitAccessOnDeployed(t *testing.T) {
	catalog := testCatalog()
	sourceURL := "https://example.com/src"
	ref := func(key string) string { return sourceRef(mcp.SourceIDForURL(sourceURL), key) }
	component := func(id, key string) types.VMCPComponent {
		return types.VMCPComponent{ID: id, Name: id, MCPServerCatalogEntryID: key}
	}
	deployedFiles := component("files", "fs-write")
	deployedFiles.ToolOverrides = []types.ToolOverride{{Name: "find", Enabled: true}}
	existing := &v1.VMCP{
		Name: "bundle",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: v1.SchemeGroupVersion.String(),
			Kind:       "MCPCatalog",
			Name:       catalog.Name,
		}},
		Spec: v1.VMCPSpec{
			SourceURL: sourceURL,
			Manifest: types.VMCPManifest{
				DisplayName: "Bundle",
				Components:  []types.VMCPComponent{component("search", "search"), deployedFiles},
			},
			ComponentCatalogReferences: map[string]string{"search": ref("search"), "files": ref("fs-write")},
		},
	}
	everyone := []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}}
	git := &v1.VMCP{Spec: v1.VMCPSpec{
		SourceURL: sourceURL,
		Manifest: types.VMCPManifest{
			DisplayName: "Bundle",
			// Git points files at another entry, so the deployed files component is not what Git grants.
			Components: []types.VMCPComponent{component("search", "search"), component("files", "fs-readonly")},
			Profiles: []types.VMCPProfile{
				{
					Name:        "all",
					Subjects:    everyone,
					Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
				},
				{
					Name:     "files",
					Subjects: everyone,
					Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{
						"search": {AllowedTools: []string{"query", "new-tool"}},
						"files":  {},
					}},
				},
			},
		},
	}}
	// A tool the deployed form does not enable is not a reason to drop Git's access changes.
	existing.Spec.Manifest.Components[0].ToolOverrides = []types.ToolOverride{{Name: "query", Enabled: true}}

	got, err := gitAccessOnDeployed(existing, git, catalog.Name, gitAccessOptions{})
	require.NoError(t, err)
	profiles := got.Spec.Manifest.Profiles
	require.Len(t, profiles, 2)
	require.False(t, profiles[0].Permissions.AllowAllComponents)
	require.Equal(t, map[string]types.VMCPComponentSet{"search": {}}, profiles[0].Permissions.AllowedComponents)
	require.Equal(t, map[string]types.VMCPComponentSet{"search": {AllowedTools: []string{"query"}}}, profiles[1].Permissions.AllowedComponents)
	require.Equal(t, existing.Spec.Manifest.Components, got.Spec.Manifest.Components)
}

func TestWithGitToolFlags(t *testing.T) {
	find, fetch := types.ToolOverride{Name: "find", Enabled: true}, types.ToolOverride{Name: "fetch", Enabled: true}
	tests := []struct {
		name     string
		deployed []types.ToolOverride
		git      []types.ToolOverride
		want     []types.ToolOverride
	}{
		{
			name:     "git restricts a component that enables every tool",
			deployed: nil,
			git:      []types.ToolOverride{{Name: "find", Enabled: true, OverrideName: "lookup"}},
			want:     []types.ToolOverride{find},
		},
		{
			name:     "git disables a tool",
			deployed: []types.ToolOverride{find, fetch},
			git:      []types.ToolOverride{find, {Name: "fetch", Enabled: false}},
			want:     []types.ToolOverride{find, {Name: "fetch", Enabled: false}},
		},
		{
			name:     "a tool git leaves out is disabled",
			deployed: []types.ToolOverride{find, fetch},
			git:      []types.ToolOverride{find},
			want:     []types.ToolOverride{find, {Name: "fetch", Enabled: false}},
		},
		{
			name:     "git enabling every tool enables the deployed ones",
			deployed: []types.ToolOverride{find, {Name: "fetch", Enabled: false}},
			git:      nil,
			want:     []types.ToolOverride{find, fetch},
		},
		{
			name:     "a tool the deployed form does not list is ignored",
			deployed: []types.ToolOverride{find},
			git:      []types.ToolOverride{find, {Name: "new", Enabled: true}},
			want:     []types.ToolOverride{find},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deployed := types.VMCPComponent{ID: "search", ToolOverrides: slices.Clone(tt.deployed)}
			got := withGitToolFlags(deployed, types.VMCPComponent{ID: "search", ToolOverrides: tt.git})
			require.Equal(t, tt.want, got.ToolOverrides)
			require.Equal(t, tt.deployed, deployed.ToolOverrides, "the deployed component is not changed")
		})
	}
}

func TestCatalogSyncReportsRefusedUpdateOnVMCP(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	recreated := f.entry.DeepCopy()
	recreated.ResourceVersion = ""
	require.NoError(t, f.client.Delete(t.Context(), f.entry))
	require.NotEmpty(t, f.sync(t))
	deployed := f.vmcp(t)
	require.NotEmpty(t, deployed.Spec.ComponentUpdateErrors["search"])

	// The entry is back, but the same sync refuses the vMCP for another reason. The reason shown
	// on the vMCP must be the current one, not the stale missing entry.
	require.NoError(t, f.client.Create(t.Context(), recreated))
	f.write(t, `components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
  - id: extra
    name: Extra
    mcpServerCatalogEntryKey: obot::default-missing-zzzzz
`)
	require.Contains(t, f.sync(t), "default-missing-zzzzz")
	got := f.vmcp(t)
	require.Equal(t, deployed.Spec.Manifest.Components, got.Spec.Manifest.Components)
	require.Len(t, got.Spec.ComponentUpdateErrors, 1)
	require.Contains(t, got.Spec.ComponentUpdateErrors[""], "default-missing-zzzzz")
}

func TestCatalogSyncReportsRevertedComponentsOnce(t *testing.T) {
	f := newObotEntryVMCPFixture(t)
	f.write(t, `components:
  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
  - id: extra
    name: Extra
    mcpServerCatalogEntryKey: obot::default-search-abcde
`)
	require.Empty(t, f.sync(t))

	require.NoError(t, f.client.Get(t.Context(), kclient.ObjectKeyFromObject(f.entry), f.entry))
	f.entry.Spec.Manifest.Config = []types.MCPConfig{
		{
			Key:      "TOKEN",
			Usage:    types.Env,
			Required: true,
		},
	}
	require.NoError(t, f.client.Update(t.Context(), f.entry))
	errs := f.sync(t)
	require.Equal(t, 1, strings.Count(errs, "kept the deployed version of a component"), errs)
	require.Len(t, f.vmcp(t).Spec.ComponentUpdateErrors, 2)
}

func TestCatalogSyncDoesNotKeepSnapshotWhenReferenceChanges(t *testing.T) {
	tests := []struct {
		name       string
		components string
		// allowAll is whether Git's all-components grant still covers the deployed component.
		allowAll bool
	}{
		{
			name: "reference changed",
			components: `  - id: search
    mcpServerCatalogEntryKey: obot::default-missing-zzzzz
`,
			allowAll: false,
		},
		{
			name: "new component",
			components: `  - id: search
    mcpServerCatalogEntryKey: obot::default-search-abcde
  - id: extra
    name: Extra
    mcpServerCatalogEntryKey: obot::default-missing-zzzzz
`,
			allowAll: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newObotEntryVMCPFixture(t)
			deployed := f.vmcp(t)
			f.write(t, "components:\n"+tt.components+`profiles:
  - name: readers
    subjects:
      - type: user
        id: "42"
    vmcpPermissions:
      allowAllComponents: true
`)
			require.Contains(t, f.sync(t), "default-missing-zzzzz")
			// The update is refused, but Git's access applies to the deployed components.
			got := f.vmcp(t)
			require.Equal(t, deployed.Spec.Manifest.Components, got.Spec.Manifest.Components)
			require.Len(t, got.Spec.Manifest.Profiles, 1)
			require.Equal(t, []types.Subject{{Type: types.SubjectTypeUser, ID: "42"}}, got.Spec.Manifest.Profiles[0].Subjects)
			// Git's grant was written for the new reference, so it does not reach the deployed component on the old one.
			require.Equal(t, tt.allowAll, got.Spec.Manifest.Profiles[0].Permissions.AllowAllComponents)
			require.Equal(t, tt.allowAll, vmcpconfig.ProfileGrantsComponent(got.Spec.Manifest.Profiles[0], "search"))
		})
	}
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

func TestReconcileRemovedVMCPsSparesFailedSources(t *testing.T) {
	tests := []struct {
		name              string
		vmcpSourceURL     string
		incompleteSources map[string]string
		wantDeleted       bool
	}{
		{
			name:          "unconfigured source, all sources read",
			vmcpSourceURL: "github.com/obot-platform/old-catalog",
			wantDeleted:   true,
		},
		{
			name:              "unconfigured source, a source failed to read",
			vmcpSourceURL:     "github.com/obot-platform/old-catalog",
			incompleteSources: map[string]string{"github.com/obot-platform/catalog": "clone failed"},
		},
		{
			name:              "respelled source failed to read",
			vmcpSourceURL:     "https://github.com/obot-platform/catalog/",
			incompleteSources: map[string]string{"github.com/obot-platform/catalog": "clone failed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			catalog := testCatalog()
			vmcp := &v1.VMCP{
				Name:      "default-bundle",
				Namespace: catalog.Namespace,
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: v1.SchemeGroupVersion.String(),
					Kind:       "MCPCatalog",
					Name:       catalog.Name,
					UID:        catalog.UID,
				}},
				Spec: v1.VMCPSpec{SourceURL: tt.vmcpSourceURL},
			}
			c := newCatalogFakeClient(catalog, vmcp)

			require.NoError(t, reconcileRemovedVMCPs(t.Context(), c, catalog, nil, nil, tt.incompleteSources))

			err := c.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &v1.VMCP{})
			require.Equal(t, tt.wantDeleted, apierrors.IsNotFound(err))
		})
	}
}
