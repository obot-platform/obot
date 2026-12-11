package adminmcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestEnsureCatalogEntry(t *testing.T) {
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
	ctx := t.Context()

	require.NoError(t, EnsureCatalogEntry(ctx, client))
	key := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: EntryID}
	var entry v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(ctx, key, &entry))
	require.Equal(t, system.DefaultCatalog, entry.Spec.MCPCatalogName)
	require.Equal(t, types.RuntimeBuiltin, entry.Spec.Manifest.Runtime)
	require.False(t, entry.Spec.Editable)
	require.Empty(t, entry.Spec.SourceURL)
	require.Len(t, entry.Spec.Manifest.ToolPreview, 1)
	require.Equal(t, "list_mcp_catalog_entries", entry.Spec.Manifest.ToolPreview[0].Name)

	// Startup leaves a current entry alone.
	require.NoError(t, EnsureCatalogEntry(ctx, client))
	var persisted v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(ctx, key, &persisted))
	require.Equal(t, entry.ResourceVersion, persisted.ResourceVersion)

	// An entry stored by an earlier release is brought up to date, such as with a tool added since.
	current := entry.Spec.Manifest
	entry.Spec.Manifest.ShortDescription = "Previously stored metadata"
	entry.Spec.Manifest.ToolPreview = nil
	require.NoError(t, client.Update(ctx, &entry))
	require.NoError(t, EnsureCatalogEntry(ctx, client))
	require.NoError(t, client.Get(ctx, key, &persisted))
	require.Equal(t, current, persisted.Spec.Manifest)
}

func TestEnsureCatalogEntryRefusesOtherRuntime(t *testing.T) {
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(&v1.MCPServerCatalogEntry{
		Name:      EntryID,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: system.DefaultCatalog,
			Manifest:       types.MCPServerCatalogEntryManifest{Name: "Someone else's entry", Runtime: types.RuntimeRemote},
		},
	}).Build()

	require.ErrorContains(t, EnsureCatalogEntry(t.Context(), client), `runtime "remote"`)
	var entry v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: EntryID}, &entry))
	require.Equal(t, "Someone else's entry", entry.Spec.Manifest.Name)
}

// The catalog entry advertises ToolPreview, so it must list exactly the tools the server serves.
func TestToolPreviewMatchesServedTools(t *testing.T) {
	server := httptest.NewServer(NewHandler())
	t.Cleanup(server.Close)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "tool preview test", Version: "1"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	served, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	var got []types.MCPServerTool
	for _, tool := range served.Tools {
		got = append(got, types.MCPServerTool{ID: tool.Name, Name: tool.Name, Description: tool.Description})
	}
	require.ElementsMatch(t, ToolPreview(), got)
}

func TestEnsureCatalogEntryAccessRule(t *testing.T) {
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
	ctx := t.Context()
	key := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: AccessRuleID}

	require.NoError(t, EnsureCatalogEntry(ctx, client))
	var rule v1.AccessControlRule
	require.NoError(t, client.Get(ctx, key, &rule))
	require.Equal(t, system.DefaultCatalog, rule.Spec.MCPCatalogID)
	require.True(t, rule.Spec.Generated)
	require.Equal(t, []types.Subject{{Type: types.SubjectTypeObotGroup, ID: types.GroupAdmin}}, rule.Spec.Manifest.Subjects)
	require.Equal(t, []types.Resource{{Type: types.ResourceTypeMCPServerCatalogEntry, ID: EntryID}}, rule.Spec.Manifest.Resources)

	// Admins own the rule after it is created, so startup keeps their edits.
	rule.Spec.Manifest.Subjects = append(rule.Spec.Manifest.Subjects, types.Subject{Type: types.SubjectTypeUser, ID: "7"})
	require.NoError(t, client.Update(ctx, &rule))
	require.NoError(t, EnsureCatalogEntry(ctx, client))
	var persisted v1.AccessControlRule
	require.NoError(t, client.Get(ctx, key, &persisted))
	require.Equal(t, rule.Spec, persisted.Spec)

	// Deleting the rule revokes access, so startup does not recreate it.
	persisted.Finalizers = nil
	require.NoError(t, client.Update(ctx, &persisted))
	require.NoError(t, client.Delete(ctx, &persisted))
	require.NoError(t, EnsureCatalogEntry(ctx, client))
	require.True(t, apierrors.IsNotFound(client.Get(ctx, key, &rule)))
}

func TestEnsureCatalogEntryRetriesAfterRuleFailure(t *testing.T) {
	failRule := true
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, client kclient.WithWatch, obj kclient.Object, opts ...kclient.CreateOption) error {
			if _, ok := obj.(*v1.AccessControlRule); ok && failRule {
				return errors.New("storage unavailable")
			}
			return client.Create(ctx, obj, opts...)
		},
	}).Build()
	ctx := t.Context()
	entryKey := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: EntryID}
	ruleKey := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: AccessRuleID}

	// A failed rule removes the new entry, so the next startup seeds both rather than an entry nobody can read.
	require.ErrorContains(t, EnsureCatalogEntry(ctx, client), "storage unavailable")
	require.True(t, apierrors.IsNotFound(client.Get(ctx, entryKey, &v1.MCPServerCatalogEntry{})))

	failRule = false
	require.NoError(t, EnsureCatalogEntry(ctx, client))
	require.NoError(t, client.Get(ctx, entryKey, &v1.MCPServerCatalogEntry{}))
	require.NoError(t, client.Get(ctx, ruleKey, &v1.AccessControlRule{}))
}

// The tool's role comes from obot_groups, which authentication fills from the user's stored role, so an API key's
// scopes can never raise it.
func TestListCatalogEntriesRole(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(&v1.MCPCatalog{Name: system.DefaultCatalog, Namespace: system.DefaultNamespace}).
		Build()
	require.NoError(t, EnsureCatalogEntry(t.Context(), storage))
	// What the vMCP component hop token carries in Groups, whatever the original credential was.
	hopGroups := []string{types.GroupMCP, types.GroupCompositeMCP, types.GroupAuthenticated}

	for _, test := range []struct {
		name       string
		obotGroups []string
		apiKey     bool
		wantErr    bool
	}{
		{
			name:       "owner session",
			obotGroups: types.RoleOwner.Groups(),
		},
		{
			name:       "owner API key",
			obotGroups: types.RoleOwner.Groups(),
			apiKey:     true,
		},
		{
			name:       "basic session",
			obotGroups: types.RoleBasic.Groups(),
			wantErr:    true,
		},
		{
			name:       "basic API key",
			obotGroups: types.RoleBasic.Groups(),
			apiKey:     true,
			wantErr:    true,
		},
		{
			name:    "agent without a role",
			apiKey:  true,
			wantErr: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &user.DefaultInfo{Groups: hopGroups, Extra: map[string][]string{}}
			if test.obotGroups != nil {
				caller.Extra["obot_groups"] = test.obotGroups
			}
			if test.apiKey {
				caller.Extra[principal.APIKeyIDExtra] = []string{"1"}
			}
			req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, storage)

			_, result, err := listCatalogEntries(req.Context(), nil, struct{}{})
			if test.wantErr {
				require.EqualError(t, err, "administrative read access is required to list MCP catalog entries")
				return
			}
			require.NoError(t, err)
			require.Len(t, result.Items, 1)
			require.Equal(t, EntryID, result.Items[0].ID)
		})
	}
}
