package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// A Git-synced entry cannot store a generated preview in its spec, so the preview is
// observed on status. A stored entry loaded from JSON must surface that observation
// through the catalog entry API, taking precedence over any preview in the manifest.
func TestGetEntryReturnsObservedToolPreview(t *testing.T) {
	entry, catalog := observedToolPreviewEntry(t)
	client := newToolPreviewClient(catalog, entry)

	request := httptest.NewRequest(http.MethodGet, "/api/mcp-catalogs/"+catalog.Name+"/entries/"+entry.Name, nil)
	request.SetPathValue("catalog_id", catalog.Name)
	request.SetPathValue("entry_id", entry.Name)
	recorder := httptest.NewRecorder()

	require.NoError(t, (&MCPCatalogHandler{}).GetEntry(api.Context{
		ResponseWriter: recorder,
		Request:        request,
		Storage:        client,
	}))

	var response types.MCPServerCatalogEntry
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Manifest.ToolPreview, 1)
	require.Equal(t, "observed", response.Manifest.ToolPreview[0].Name)
}

// A minimal listing must not leak the observed preview through the manifest merge.
func TestListEntriesMinimalHidesObservedToolPreview(t *testing.T) {
	entry, catalog := observedToolPreviewEntry(t)
	client := newToolPreviewClient(catalog, entry)

	request := httptest.NewRequest(http.MethodGet, "/api/mcp-catalogs/"+catalog.Name+"/entries?all=true&minimal=true", nil)
	request.SetPathValue("catalog_id", catalog.Name)
	recorder := httptest.NewRecorder()

	require.NoError(t, (&MCPCatalogHandler{}).ListEntries(api.Context{
		ResponseWriter: recorder,
		Request:        request,
		Storage:        client,
		User:           &user.DefaultInfo{Groups: []string{types.GroupAdminReadonly}},
	}))

	var response types.MCPServerCatalogEntryList
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Items, 1)
	require.Empty(t, response.Items[0].Manifest.ToolPreview)
}

func newToolPreviewClient(objects ...kclient.Object) kclient.WithWatch {
	return fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(objects...).
		Build()
}

func observedToolPreviewEntry(t *testing.T) (*v1.MCPServerCatalogEntry, *v1.MCPCatalog) {
	t.Helper()

	var entry v1.MCPServerCatalogEntry
	require.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"name": "entry", "namespace": "default"},
		"spec": {
			"mcpCatalogName": "default",
			"sourceURL": "https://github.com/obot-platform/mcp-catalog",
			"editable": false,
			"manifest": {
				"name": "Entry",
				"runtime": "remote",
				"toolPreview": [{"name": "from-yaml"}]
			}
		},
		"status": {
			"toolPreview": [{"name": "observed"}]
		}
	}`), &entry))

	catalog := &v1.MCPCatalog{
		ObjectMeta: metav1.ObjectMeta{
			Name:      system.DefaultCatalog,
			Namespace: system.DefaultNamespace,
		},
	}
	entry.Spec.MCPCatalogName = catalog.Name
	entry.Namespace = catalog.Namespace

	return &entry, catalog
}
