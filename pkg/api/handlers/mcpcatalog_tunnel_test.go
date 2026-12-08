package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestSyncedCatalogTunnelAssignment(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		target = "https://inventory.example/mcp"
	)
	catalog := &v1.MCPCatalog{
		Name:      system.DefaultCatalog,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPCatalogSpec{
			SourceURLs: []string{source},
		},
	}
	entry := &v1.MCPServerCatalogEntry{
		Name:      "inventory-entry",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      source,
			Manifest: types.MCPServerCatalogEntryManifest{
				EntryKey: "inventory",
				Runtime:  types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{
					FixedURL: target,
				},
			},
		},
	}
	configuredTunnel := &v1.MCPTunnel{
		Name:      "mt1office",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPTunnelSpec{
			Manifest: types.MCPTunnelManifest{
				DisplayName: "Office",
				AllowedURLs: []string{target},
			},
		},
	}
	rejectCatalogUpdate, readdDuringAssignment := false, false
	updateError := errors.New("catalog update failed")
	storage := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, client kclient.WithWatch, obj kclient.Object, opts ...kclient.UpdateOption) error {
				if _, ok := obj.(*v1.MCPCatalog); ok && rejectCatalogUpdate {
					return updateError
				}
				if _, ok := obj.(*v1.MCPServerCatalogEntry); ok && readdDuringAssignment {
					readdDuringAssignment = false
					var updated v1.MCPCatalog
					require.NoError(t, client.Get(ctx, kclient.ObjectKeyFromObject(catalog), &updated))
					updated.SetSources(nil)
					updated.SetSources([]string{source})
					require.NoError(t, client.Update(ctx, &updated))
				}
				return client.Update(ctx, obj, opts...)
			},
		}).
		WithIndex(entry, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(catalog, entry, configuredTunnel).Build()
	handler := &MCPCatalogHandler{}
	path := "/api/mcp-catalogs/" + catalog.Name + "/entries/by-key/inventory/tunnel?sourceURL=" + url.QueryEscape(source)
	values := map[string]string{"catalog_id": catalog.Name, "entry_key": "inventory"}

	req, _ := catalogEntryRequest(t, storage, nil, http.MethodGet, path, nil, values)
	require.ErrorContains(t, handler.GetTunnelAssignment(req), "tunnel assignment not found")
	req.User = testUserWithRole("auditor", types.GroupAuditor)
	require.ErrorContains(t, handler.GetTunnelAssignment(req), "require an administrator")

	input := catalogTunnelAssignmentRequest{TunnelName: configuredTunnel.Name, ExpectedURL: target}
	stale := input
	stale.ExpectedURL += "/elsewhere"
	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPut, path, stale, values)
	require.ErrorContains(t, handler.PutTunnelAssignment(req), "must match the current Git")

	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPut, path, input, values)
	require.NoError(t, handler.PutTunnelAssignment(req))
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	requestID := catalog.Annotations[v1.MCPCatalogSyncAnnotation]
	require.NotEmpty(t, requestID)

	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPut, path, input, values)
	require.NoError(t, handler.PutTunnelAssignment(req))
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	require.NotEqual(t, requestID, catalog.Annotations[v1.MCPCatalogSyncAnnotation])

	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(entry), entry))
	require.Empty(t, entry.Spec.Manifest.RemoteConfig.TunnelName)
	entry.Spec.Manifest.RemoteConfig.FixedURL += "/changed"
	require.NoError(t, storage.Update(t.Context(), entry))

	req, response := catalogEntryRequest(t, storage, nil, http.MethodGet, path, nil, values)
	require.NoError(t, handler.GetTunnelAssignment(req))
	var state catalogTunnelAssignmentResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &state))
	require.Equal(t, target, state.ExpectedURL)
	require.Equal(t, entry.Spec.Manifest.RemoteConfig.FixedURL, state.CurrentURL)
	require.False(t, state.Valid)

	for range 2 {
		previousRequest := catalog.Annotations[v1.MCPCatalogSyncAnnotation]
		req, response = catalogEntryRequest(t, storage, nil, http.MethodDelete, path, nil, values)
		require.NoError(t, handler.DeleteTunnelAssignment(req))
		require.Equal(t, http.StatusNoContent, response.Code)
		require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
		require.NotEmpty(t, catalog.Annotations[v1.MCPCatalogSyncAnnotation])
		require.NotEqual(t, previousRequest, catalog.Annotations[v1.MCPCatalogSyncAnnotation])
	}
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(entry), entry))
	require.Nil(t, entry.Spec.TunnelAssignment)

	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPut, path, catalogTunnelAssignmentRequest{
		TunnelName:  configuredTunnel.Name,
		ExpectedURL: target,
	}, values)
	entry.Spec.Manifest.RemoteConfig.FixedURL = target
	require.NoError(t, storage.Update(t.Context(), entry))
	require.NoError(t, handler.PutTunnelAssignment(req))

	gateway := newHandlerTestGateway(t)
	updateSources := func(sources []string) error {
		t.Helper()
		request, _ := catalogEntryRequest(t, storage, gateway, http.MethodPut, "/api/mcp-catalogs/"+catalog.Name,
			types.MCPCatalogManifest{SourceURLs: sources}, map[string]string{"catalog_id": catalog.Name})
		return handler.Update(request)
	}
	require.NoError(t, updateSources(nil))
	rejectCatalogUpdate = true
	require.ErrorIs(t, updateSources([]string{source}), updateError)
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	require.Empty(t, catalog.Spec.SourceURLs)
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(entry), entry))
	require.NotNil(t, entry.Spec.TunnelAssignment, "a failed catalog update must not mutate the entry")

	rejectCatalogUpdate = false
	require.NoError(t, updateSources([]string{source}))
	req, _ = catalogEntryRequest(t, storage, nil, http.MethodGet, path, nil, values)
	require.ErrorContains(t, handler.GetTunnelAssignment(req), "tunnel assignment not found")

	readdDuringAssignment = true
	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPut, path, input, values)
	err := handler.PutTunnelAssignment(req)
	require.ErrorContains(t, err, "catalog source changed")
	var conflict *types.ErrHTTP
	require.ErrorAs(t, err, &conflict)
	require.Equal(t, http.StatusConflict, conflict.Code)

	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPut, path, input, values)
	require.NoError(t, handler.PutTunnelAssignment(req))
	req, _ = catalogEntryRequest(t, storage, nil, http.MethodGet, path, nil, values)
	require.NoError(t, handler.GetTunnelAssignment(req))
}

func TestVMCPUpgradeAdoptsCatalogTunnelAssignment(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		target = "https://example.com/mcp"
	)
	entry := vmcpCatalogEntryForTest("entry")
	entry.Spec.Editable = false
	entry.Spec.SourceURL = source
	entry.Spec.Manifest.EntryKey = "inventory"
	entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: target}
	configuredTunnel := &v1.MCPTunnel{
		Name:      "mt1office",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPTunnelSpec{Manifest: types.MCPTunnelManifest{
			DisplayName: "Office",
			AllowedURLs: []string{target},
		}},
	}
	other := vmcpCatalogEntryForTest("other")
	other.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/other"}
	catalog := &v1.MCPCatalog{
		Name:      entry.Spec.MCPCatalogName,
		Namespace: entry.Namespace,
		Spec:      v1.MCPCatalogSpec{SourceURLs: []string{source}},
	}
	storage := newVMCPTestStorage(catalog, entry, other, configuredTunnel)
	handler := vmcpHandlerForTest(t, storage)
	admin := testUserWithRole("admin", types.GroupAdmin)
	manifest := testVMCPManifest()
	manifest.Components = append(manifest.Components, types.VMCPComponent{Name: "other", MCPServerCatalogEntryID: other.Name})
	created := callVMCPCreate(t, storage, newHandlerTestGateway(t), handler, manifest, admin)
	getComponents := func() []types.VMCPComponent {
		t.Helper()
		var current v1.VMCP
		require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}, &current))
		require.Len(t, current.Spec.Manifest.Components, 2)
		return current.Spec.Manifest.Components
	}
	upgrade := func() error {
		t.Helper()
		req, _ := catalogEntryRequest(t, storage, nil, http.MethodPost, "/api/vmcps/"+created.ID+"/trigger-update", nil, map[string]string{"vmcp_id": created.ID})
		return handler.TriggerUpdate(req)
	}

	original := getComponents()[0]
	entry.Spec.TunnelAssignment = &v1.CatalogEntryTunnelAssignment{
		SourceURL:   source,
		EntryKey:    "inventory",
		TunnelName:  configuredTunnel.Name,
		ExpectedURL: target,
	}
	require.NoError(t, storage.Update(t.Context(), entry))
	require.Equal(t, original.SourceDigest, getComponents()[0].SourceDigest)
	require.NoError(t, upgrade())
	adopted := getComponents()[0]
	require.Equal(t, configuredTunnel.Name, adopted.CatalogEntry.Manifest.RemoteConfig.TunnelName)
	require.NotEqual(t, original.SourceDigest, adopted.SourceDigest)

	entry.Spec.Manifest.RemoteConfig.FixedURL += "/changed"
	require.NoError(t, storage.Update(t.Context(), entry))
	other.Spec.Manifest.RemoteConfig.FixedURL += "/changed"
	require.NoError(t, storage.Update(t.Context(), other))
	require.NoError(t, upgrade())
	components := getComponents()
	require.Equal(t, adopted.SourceDigest, components[0].SourceDigest)
	require.Equal(t, other.Spec.Manifest.RemoteConfig.FixedURL, components[1].CatalogEntry.Manifest.RemoteConfig.FixedURL)

	entry.Spec.TunnelAssignment = nil
	require.NoError(t, storage.Update(t.Context(), entry))
	require.NoError(t, upgrade())
	require.Empty(t, getComponents()[0].CatalogEntry.Manifest.RemoteConfig.TunnelName)
}

func TestCatalogPreviewsBlockUnassignedRequiredTunnel(t *testing.T) {
	catalog := &v1.MCPCatalog{
		Name:      "catalog",
		Namespace: system.DefaultNamespace,
	}
	entry := &v1.MCPServerCatalogEntry{
		Name:      "inventory",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      "https://example.com/catalog",
			Manifest: types.MCPServerCatalogEntryManifest{
				EntryKey: "inventory",
				Runtime:  types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{
					FixedURL:       "http://127.0.0.1:8080/mcp",
					TunnelRequired: true,
				},
			},
		},
	}
	storage := newFakeStorage(t, catalog, entry)
	// No OAuth checker or session manager is installed. The handlers must
	// return before attempting discovery or opening a preview connection.
	handler := &MCPCatalogHandler{}
	values := map[string]string{"catalog_id": catalog.Name, "entry_id": entry.Name}
	path := "/api/mcp-catalogs/catalog/entries/inventory/generate-tool-previews"
	req, _ := catalogEntryRequest(t, storage, nil, http.MethodPost, path+"?dryRun=true", map[string]string{}, values)
	require.ErrorContains(t, handler.GenerateToolPreviews(req), "MCP tunnel assignment required")

	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPost, path+"/oauth-url?dryRun=true", map[string]string{}, values)
	require.ErrorContains(t, handler.GenerateToolPreviewsOAuthURL(req), "MCP tunnel assignment required")
}

// TestDeleteTunnelAssignmentClearsAnAssignmentThatIsNotCurrent checks that DELETE removes a saved assignment even when
// it was saved under an earlier configuration of its source, which no reader treats as current.
func TestDeleteTunnelAssignmentClearsAnAssignmentThatIsNotCurrent(t *testing.T) {
	const source = "https://example.com/catalog"
	catalog := &v1.MCPCatalog{
		Name:      system.DefaultCatalog,
		Namespace: system.DefaultNamespace,
	}
	catalog.SetSources([]string{source})
	entry := &v1.MCPServerCatalogEntry{
		Name:        "inventory-entry",
		Namespace:   system.DefaultNamespace,
		Annotations: map[string]string{v1.CatalogEntryTunnelSourceRevisionAnnotation: "an-earlier-configuration"},
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      source,
			Manifest: types.MCPServerCatalogEntryManifest{
				EntryKey:     "inventory",
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{FixedURL: "https://inventory.example/mcp"},
			},
			TunnelAssignment: &v1.CatalogEntryTunnelAssignment{
				SourceURL:   source,
				EntryKey:    "inventory",
				TunnelName:  "mt1office",
				ExpectedURL: "https://inventory.example/mcp",
			},
		},
	}
	storage := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).
		WithIndex(entry, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(catalog, entry).Build()
	require.Nil(t, catalog.CurrentTunnelAssignment(entry), "the assignment must not be current for this test")

	path := "/api/mcp-catalogs/" + catalog.Name + "/entries/by-key/inventory/tunnel?sourceURL=" + url.QueryEscape(source)
	req, response := catalogEntryRequest(t, storage, nil, http.MethodDelete, path, nil, map[string]string{"catalog_id": catalog.Name, "entry_key": "inventory"})
	require.NoError(t, (&MCPCatalogHandler{}).DeleteTunnelAssignment(req))
	require.Equal(t, http.StatusNoContent, response.Code)

	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(entry), entry))
	require.Nil(t, entry.Spec.TunnelAssignment)
	require.NotContains(t, entry.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
}
