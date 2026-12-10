package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	req.User = testUserWithRole("readonly-admin", types.GroupAdminReadonly)
	require.ErrorContains(t, handler.GetTunnelAssignment(req), "tunnel assignment not found")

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
	// A rename's old object, which keeps the assignment until catalog sync moves it to the entry resolved here. The
	// delete must clear it too, or the move would bring the assignment back.
	renamedFrom := entry.DeepCopy()
	renamedFrom.Name = "inventory-old"
	renamedFrom.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
	entry.CreationTimestamp = metav1.Now()
	storage := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).
		WithIndex(entry, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(catalog, entry, renamedFrom).Build()
	require.Nil(t, catalog.CurrentTunnelAssignment(entry), "the assignment must not be current for this test")

	path := "/api/mcp-catalogs/" + catalog.Name + "/entries/by-key/inventory/tunnel?sourceURL=" + url.QueryEscape(source)
	req, response := catalogEntryRequest(t, storage, nil, http.MethodDelete, path, nil, map[string]string{"catalog_id": catalog.Name, "entry_key": "inventory"})
	require.NoError(t, (&MCPCatalogHandler{}).DeleteTunnelAssignment(req))
	require.Equal(t, http.StatusNoContent, response.Code)

	for _, cleared := range []*v1.MCPServerCatalogEntry{entry, renamedFrom} {
		require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(cleared), cleared))
		require.Nil(t, cleared.Spec.TunnelAssignment, "%s kept the assignment", cleared.Name)
		require.NotContains(t, cleared.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
	}
}

// TestTunnelAssignmentResolvesTheObjectHoldingTheAssignment checks the state left when Git renames an entry and then
// renames it back during a partial sync: sync moved the assignment back to the older object, and the newer one is a
// leftover. GET and PUT must resolve the older object. Writing to the newer one would be thrown away by the next sync,
// which keeps the assignment the object Git defines already holds.
func TestTunnelAssignmentResolvesTheObjectHoldingTheAssignment(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		target = "https://inventory.example/mcp"
	)
	catalog := &v1.MCPCatalog{
		Name:      system.DefaultCatalog,
		Namespace: system.DefaultNamespace,
	}
	catalog.SetSources([]string{source})
	holder := &v1.MCPServerCatalogEntry{
		Name:              "inventory",
		Namespace:         system.DefaultNamespace,
		CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour)),
		Annotations:       map[string]string{v1.CatalogEntryTunnelSourceRevisionAnnotation: catalog.TunnelSourceRevision(source)},
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      source,
			Manifest: types.MCPServerCatalogEntryManifest{
				EntryKey:     "inventory",
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{FixedURL: target},
			},
			TunnelAssignment: &v1.CatalogEntryTunnelAssignment{
				SourceURL:   source,
				EntryKey:    "inventory",
				TunnelName:  "mt1office",
				ExpectedURL: target,
			},
		},
	}
	leftover := holder.DeepCopy()
	leftover.Name = "warehouse-inventory"
	leftover.CreationTimestamp = metav1.Now()
	leftover.Annotations = nil
	leftover.Spec.TunnelAssignment = nil
	tunnels := []kclient.Object{}
	for _, name := range []string{"mt1office", "mt1other"} {
		tunnels = append(tunnels, &v1.MCPTunnel{
			Name:      name,
			Namespace: system.DefaultNamespace,
			Spec:      v1.MCPTunnelSpec{Manifest: types.MCPTunnelManifest{DisplayName: name, AllowedURLs: []string{target}}},
		})
	}
	storage := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).
		WithIndex(holder, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(append(tunnels, catalog, holder, leftover)...).Build()
	handler := &MCPCatalogHandler{}
	path := "/api/mcp-catalogs/" + catalog.Name + "/entries/by-key/inventory/tunnel?sourceURL=" + url.QueryEscape(source)
	values := map[string]string{"catalog_id": catalog.Name, "entry_key": "inventory"}

	req, response := catalogEntryRequest(t, storage, nil, http.MethodGet, path, nil, values)
	require.NoError(t, handler.GetTunnelAssignment(req))
	var state catalogTunnelAssignmentResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &state))
	require.Equal(t, "mt1office", state.TunnelName)

	req, _ = catalogEntryRequest(t, storage, nil, http.MethodPut, path, catalogTunnelAssignmentRequest{TunnelName: "mt1other", ExpectedURL: target}, values)
	require.NoError(t, handler.PutTunnelAssignment(req))
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(holder), holder))
	require.Equal(t, "mt1other", holder.Spec.TunnelAssignment.TunnelName)
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(leftover), leftover))
	require.Nil(t, leftover.Spec.TunnelAssignment)
}

// TestCatalogTunnelAssignmentSeparatesInvalidFromUnchecked checks that an assignment to a tunnel that does not exist is
// reported as invalid, while a tunnel read that fails is returned as an error: it says nothing about the assignment,
// and automation reading the API must not take it for one.
func TestCatalogTunnelAssignmentSeparatesInvalidFromUnchecked(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		target = "https://inventory.example/mcp"
	)
	catalog := &v1.MCPCatalog{
		Name:      system.DefaultCatalog,
		Namespace: system.DefaultNamespace,
	}
	catalog.SetSources([]string{source})
	entry := &v1.MCPServerCatalogEntry{
		Name:        "inventory-entry",
		Namespace:   system.DefaultNamespace,
		Annotations: map[string]string{v1.CatalogEntryTunnelSourceRevisionAnnotation: catalog.TunnelSourceRevision(source)},
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      source,
			Manifest: types.MCPServerCatalogEntryManifest{
				EntryKey:     "inventory",
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{FixedURL: target},
			},
			TunnelAssignment: &v1.CatalogEntryTunnelAssignment{
				SourceURL:   source,
				EntryKey:    "inventory",
				TunnelName:  "mt1office",
				ExpectedURL: target,
			},
		},
	}
	readError := errors.New("storage unavailable")
	path := "/api/mcp-catalogs/" + catalog.Name + "/entries/by-key/inventory/tunnel?sourceURL=" + url.QueryEscape(source)
	values := map[string]string{"catalog_id": catalog.Name, "entry_key": "inventory"}
	input := catalogTunnelAssignmentRequest{TunnelName: "mt1office", ExpectedURL: target}

	for _, tt := range []struct {
		name         string
		tunnelError  error
		wantInvalid  bool
		wantReadFail bool
	}{
		{
			name:        "tunnel does not exist",
			wantInvalid: true,
		},
		{
			name:         "tunnel read fails",
			tunnelError:  readError,
			wantReadFail: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storage := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).
				WithIndex(entry, "spec.mcpCatalogName", func(obj kclient.Object) []string {
					return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
				}).
				WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, client kclient.WithWatch, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
						if _, ok := obj.(*v1.MCPTunnel); ok && tt.tunnelError != nil {
							return tt.tunnelError
						}
						return client.Get(ctx, key, obj, opts...)
					},
				}).
				WithObjects(catalog.DeepCopy(), entry.DeepCopy()).Build()
			handler := &MCPCatalogHandler{}

			req, _ := catalogEntryRequest(t, storage, nil, http.MethodPut, path, input, values)
			err := handler.PutTunnelAssignment(req)
			var httpErr *types.ErrHTTP
			isBadRequest := errors.As(err, &httpErr) && httpErr.Code == http.StatusBadRequest
			require.Equal(t, tt.wantInvalid, isBadRequest, "PUT error: %v", err)
			require.Error(t, err)
			if tt.wantReadFail {
				require.ErrorIs(t, err, readError)
			}

			req, response := catalogEntryRequest(t, storage, nil, http.MethodGet, path, nil, values)
			err = handler.GetTunnelAssignment(req)
			if tt.wantReadFail {
				require.ErrorIs(t, err, readError)
				return
			}
			require.NoError(t, err)
			var got catalogTunnelAssignmentResponse
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &got))
			require.False(t, got.Valid)
			require.NotEmpty(t, got.Reason)
		})
	}
}

// TestTunnelChangesWaitForAnAssignmentBeingSaved checks that deleting a tunnel, or narrowing what it allows, cannot slip
// in between an assignment's tunnel check and its write. The assignment is held in the middle of its write, after
// storage admission has checked it, while the tunnel change is attempted: the change must wait for it, and then be
// refused because the assignment now depends on the tunnel. Without the shared lock it ran at once, and left an
// assignment to a tunnel that was gone.
func TestTunnelChangesWaitForAnAssignmentBeingSaved(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		target = "https://inventory.internal/mcp"
	)
	for _, tt := range []struct {
		name   string
		change func(req api.Context) error
	}{
		{
			name: "delete",
			change: func(req api.Context) error {
				return NewMCPTunnelHandler(nil).Delete(req)
			},
		},
		{
			name: "narrow",
			change: func(req api.Context) error {
				return NewMCPTunnelHandler(nil).Update(req)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			catalog, entry, tunnel := assignmentAdmissionFixtures(source, target)

			writing, release := make(chan struct{}), make(chan struct{})
			gateway := newHandlerTestGateway(t)
			storage := storageWithReferenceAdmission(t, tunnelAssignmentStorage(catalog, entry, tunnel), gateway, nil, func(obj kclient.Object) {
				if _, ok := obj.(*v1.MCPServerCatalogEntry); ok {
					close(writing)
					<-release
				}
			})

			path := "/api/mcp-catalogs/" + catalog.Name + "/entries/by-key/inventory/tunnel?sourceURL=" + url.QueryEscape(source)
			putRequest, _ := catalogEntryRequest(t, storage, gateway, http.MethodPut, path, catalogTunnelAssignmentRequest{
				TunnelName:  tunnel.Name,
				ExpectedURL: target,
			}, map[string]string{"catalog_id": catalog.Name, "entry_key": "inventory"})
			put := make(chan error, 1)
			go func() { put <- (&MCPCatalogHandler{}).PutTunnelAssignment(putRequest) }()
			<-writing

			body := `{"displayName":"Office","allowedURLs":["https://elsewhere.internal/mcp"]}`
			changeRequest := httptest.NewRequest(http.MethodPut, "/api/mcp-tunnels/"+tunnel.Name, strings.NewReader(body))
			changeRequest.SetPathValue("id", tunnel.Name)
			change := make(chan error, 1)
			go func() {
				change <- tt.change(api.Context{
					ResponseWriter: httptest.NewRecorder(),
					Request:        changeRequest,
					Storage:        storage,
					GatewayClient:  gateway,
				})
			}()

			select {
			case err := <-change:
				t.Fatalf("the tunnel change ran while an assignment was being saved: %v", err)
			case <-time.After(200 * time.Millisecond):
			}

			close(release)
			require.NoError(t, <-put)
			var httpErr *types.ErrHTTP
			err := <-change
			require.ErrorAs(t, err, &httpErr)
			require.Equal(t, http.StatusBadRequest, httpErr.Code)

			var stored v1.MCPTunnel
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(tunnel), &stored), "the tunnel was deleted")
			require.Equal(t, []string{target}, stored.Spec.Manifest.AllowedURLs, "the tunnel was narrowed")
		})
	}
}

func tunnelAssignmentStorage(objs ...kclient.Object) *fake.ClientBuilder {
	return fake.NewClientBuilder().WithScheme(storagescheme.Scheme).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.manifest.remoteConfig.tunnelName", mcpServerCatalogEntryIndex("spec.manifest.remoteConfig.tunnelName")).
		WithObjects(objs...)
}

// storageWithReferenceAdmission admits updates as storage does in the server, with the tunnel reference admitter
// under the gateway's tunnel policy lock. beforeAdmit runs before admission, and beforeWrite once it admits the write.
func storageWithReferenceAdmission(t *testing.T, builder *fake.ClientBuilder, gateway *gclient.Client, beforeAdmit, beforeWrite func(kclient.Object)) kclient.WithWatch {
	t.Helper()
	var admitter *tunnel.ReferenceAdmitter
	storage := builder.WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, client kclient.WithWatch, obj kclient.Object, opts ...kclient.UpdateOption) error {
			if beforeAdmit != nil {
				beforeAdmit(obj)
			}
			return admitter.Admit(ctx, obj, func() error {
				if beforeWrite != nil {
					beforeWrite(obj)
				}
				return client.Update(ctx, obj, opts...)
			})
		},
	}).Build()
	admitter = tunnel.NewReferenceAdmitter(storage, gateway.WithTunnelPolicyLock, nil)
	return storage
}

func assignmentAdmissionFixtures(source, target string) (*v1.MCPCatalog, *v1.MCPServerCatalogEntry, *v1.MCPTunnel) {
	catalog := &v1.MCPCatalog{
		Name:      system.DefaultCatalog,
		Namespace: system.DefaultNamespace,
	}
	catalog.SetSources([]string{source})
	entry := &v1.MCPServerCatalogEntry{
		Name:        "inventory-entry",
		Namespace:   system.DefaultNamespace,
		Annotations: map[string]string{},
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      source,
			Manifest: types.MCPServerCatalogEntryManifest{
				EntryKey:     "inventory",
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{FixedURL: target},
			},
		},
	}
	tunnel := &v1.MCPTunnel{
		Name:      "mt1office",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPTunnelSpec{
			Manifest: types.MCPTunnelManifest{DisplayName: "Office", AllowedURLs: []string{target}},
		},
	}
	return catalog, entry, tunnel
}

func putAssignmentWithTimeout(t *testing.T, storage kclient.WithWatch, gateway *gclient.Client, catalog *v1.MCPCatalog, source, tunnelName, target string) error {
	t.Helper()
	path := "/api/mcp-catalogs/" + catalog.Name + "/entries/by-key/inventory/tunnel?sourceURL=" + url.QueryEscape(source)
	req, _ := catalogEntryRequest(t, storage, gateway, http.MethodPut, path, catalogTunnelAssignmentRequest{
		TunnelName:  tunnelName,
		ExpectedURL: target,
	}, map[string]string{"catalog_id": catalog.Name, "entry_key": "inventory"})
	// A PUT that holds the tunnel policy lock around its write waits for admission to take it again; this fails
	// fast instead of hanging.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	req.Request = req.WithContext(ctx)
	return (&MCPCatalogHandler{}).PutTunnelAssignment(req)
}

func TestPutTunnelAssignmentSavesThroughReferenceAdmission(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		target = "https://inventory.internal/mcp"
	)
	catalog, entry, tunnel := assignmentAdmissionFixtures(source, target)
	gateway := newHandlerTestGateway(t)
	storage := storageWithReferenceAdmission(t, tunnelAssignmentStorage(catalog, entry, tunnel), gateway, nil, nil)

	require.NoError(t, putAssignmentWithTimeout(t, storage, gateway, catalog, source, tunnel.Name, target))

	var stored v1.MCPServerCatalogEntry
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(entry), &stored))
	require.NotNil(t, stored.Spec.TunnelAssignment)
	require.Equal(t, tunnel.Name, stored.Spec.TunnelAssignment.TunnelName)
}

func TestPutTunnelAssignmentRejectedWhenTunnelNarrowsBeforeWrite(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		target = "https://inventory.internal/mcp"
	)
	catalog, entry, tunnel := assignmentAdmissionFixtures(source, target)
	gateway := newHandlerTestGateway(t)
	var storage kclient.WithWatch
	storage = storageWithReferenceAdmission(t, tunnelAssignmentStorage(catalog, entry, tunnel), gateway, func(obj kclient.Object) {
		if _, ok := obj.(*v1.MCPServerCatalogEntry); !ok {
			return
		}
		var current v1.MCPTunnel
		require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(tunnel), &current))
		current.Spec.Manifest.AllowedURLs = []string{"https://elsewhere.internal/mcp"}
		require.NoError(t, storage.Update(t.Context(), &current))
	}, nil)

	err := putAssignmentWithTimeout(t, storage, gateway, catalog, source, tunnel.Name, target)
	require.True(t, apierrors.IsBadRequest(err), "got %v", err)

	var stored v1.MCPServerCatalogEntry
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(entry), &stored))
	require.Nil(t, stored.Spec.TunnelAssignment)
}
