package adminmcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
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

type fakeUsers struct{}

type fakeProviders struct{ name string }

type fakeGroups struct{}

type resetGroups struct{}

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
	var previewNames []string
	for _, p := range entry.Spec.Manifest.ToolPreview {
		previewNames = append(previewNames, p.Name)
	}
	require.Equal(t, []string{"search_mcp_catalog_entries", "get_mcp_catalog_entry", "search_users", "search_groups", "search_vmcps", "get_vmcp"}, previewNames)
	require.Equal(t, description, entry.Spec.Manifest.ShortDescription)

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
func TestSearchCatalogEntriesRole(t *testing.T) {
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
			req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, storage, nil, nil)

			_, result, err := searchCatalogEntries(req.Context(), nil, searchInput{})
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

func TestSearchCatalogEntries(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(
			&v1.MCPCatalog{Name: system.DefaultCatalog, Namespace: system.DefaultNamespace},
			&v1.MCPServerCatalogEntry{
				Name: "github", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName: system.DefaultCatalog,
					SourceURL:      "https://git.example/catalog",
					Manifest:       types.MCPServerCatalogEntryManifest{Name: "GitHub", EntryKey: "github", ShortDescription: "Repos"},
				},
			},
			&v1.MCPServerCatalogEntry{
				Name: "jira", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName: system.DefaultCatalog,
					Manifest:       types.MCPServerCatalogEntryManifest{Name: "Jira", ShortDescription: "Issues"},
				},
			},
		).
		Build()
	require.NoError(t, EnsureCatalogEntry(t.Context(), storage))
	caller := &user.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleOwner.Groups()}}
	req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, storage, nil, nil)

	for _, test := range []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "empty query returns everything",
			query: "",
			want:  []string{"github", "jira", EntryID},
		},
		{
			name:  "name is case-insensitive",
			query: "GIT",
			want:  []string{"github"},
		},
		{
			name:  "description",
			query: "issues",
			want:  []string{"jira"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, result, err := searchCatalogEntries(req.Context(), nil, searchInput{Query: test.query})
			require.NoError(t, err)
			var ids []string
			for _, item := range result.Items {
				ids = append(ids, item.ID)
				switch item.ID {
				case "github":
					require.Equal(t, "https://git.example/catalog", item.SourceURL)
					require.Equal(t, "github", item.EntryKey)
					// The reference a Git vMCP needs: the source ID (no scheme, no trailing slash), then the entry key.
					require.Equal(t, "git.example/catalog::github", item.CatalogReference)
				case "jira":
					// An entry without a Git source is referenced by its stored ID.
					require.Equal(t, "obot::jira", item.CatalogReference)
				}
			}
			require.ElementsMatch(t, test.want, ids)
		})
	}
}

func TestGetCatalogEntry(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).
		WithObjects(
			&v1.MCPServerCatalogEntry{
				Name: "github", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName:   system.DefaultCatalog,
					SourceURL:        "https://git.example/catalog",
					UnsupportedTools: []string{"x"},
					Manifest: types.MCPServerCatalogEntryManifest{
						Name:     "GitHub",
						EntryKey: "github",
						Config: []types.MCPConfig{
							{Key: "API_KEY", Sensitive: true, Value: "s3cret"},
							{Key: "REGION", Value: "us"},
						},
						ToolPreview: []types.MCPServerTool{{Name: "create_issue", Description: "Create"}},
					},
				},
				Status: v1.MCPServerCatalogEntryStatus{OAuthCredentialConfigured: true},
			},
			&v1.MCPServerCatalogEntry{
				Name: "npx", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName: system.DefaultCatalog,
					Manifest: types.MCPServerCatalogEntryManifest{
						Runtime:   types.RuntimeNPX,
						NPXConfig: &types.NPXRuntimeConfig{Package: "pkg", Args: []string{"--token=${EXTRA_TOKEN}"}},
					},
				},
			},
			&v1.MCPServerCatalogEntry{
				Name: "api", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName: system.DefaultCatalog,
					Manifest: types.MCPServerCatalogEntryManifest{
						Runtime:       types.RuntimeOpenAPI,
						OpenAPIConfig: &types.OpenAPIRuntimeConfig{BaseURL: "https://api.example", Schema: &types.OpenAPISchema{Raw: json.RawMessage(`"HUGE"`)}},
					},
				},
			},
			&v1.MCPServerCatalogEntry{
				Name: "bare", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{MCPCatalogName: system.DefaultCatalog},
			},
		).Build()
	caller := &user.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleOwner.Groups()}}
	req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, storage, nil, nil)

	_, got, err := getCatalogEntry(req.Context(), nil, getInput{ID: "github"})
	require.NoError(t, err)
	require.Equal(t, "", got.Manifest.Config[0].Value)
	require.Equal(t, "us", got.Manifest.Config[1].Value)
	require.Nil(t, got.Manifest.ToolPreview)
	require.True(t, got.ToolPreviewAvailable)
	require.Equal(t, []toolSummary{{Name: "create_issue", Description: "Create"}}, got.Tools)
	require.Equal(t, []string{"x"}, got.UnsupportedTools)
	require.True(t, got.OAuthCredentialConfigured)
	require.Equal(t, "git.example/catalog::github", got.CatalogReference)

	var stored v1.MCPServerCatalogEntry
	require.NoError(t, storage.Get(req.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: "github"}, &stored))
	require.Equal(t, "s3cret", stored.Spec.Manifest.Config[0].Value)
	require.NotNil(t, stored.Spec.Manifest.ToolPreview)

	// Like the REST view: undeclared ${VAR} references become config items and the OpenAPI schema is omitted.
	_, got, err = getCatalogEntry(req.Context(), nil, getInput{ID: "npx"})
	require.NoError(t, err)
	require.Len(t, got.Manifest.Config, 1)
	require.Equal(t, "EXTRA_TOKEN", got.Manifest.Config[0].Key)

	_, got, err = getCatalogEntry(req.Context(), nil, getInput{ID: "api"})
	require.NoError(t, err)
	require.Equal(t, "https://api.example", got.Manifest.OpenAPIConfig.BaseURL)
	require.Nil(t, got.Manifest.OpenAPIConfig.Schema)
	require.NoError(t, storage.Get(req.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: "api"}, &stored))
	require.NotNil(t, stored.Spec.Manifest.OpenAPIConfig.Schema)

	_, got, err = getCatalogEntry(req.Context(), nil, getInput{ID: "bare"})
	require.NoError(t, err)
	require.Equal(t, "obot::bare", got.CatalogReference)
	require.False(t, got.ToolPreviewAvailable)
	require.Empty(t, got.Tools)
}

func TestGetCatalogEntryStatusToolPreviewPrecedence(t *testing.T) {
	storage := fake.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithObjects(
			&v1.MCPServerCatalogEntry{
				Name: "git-entry", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName: system.DefaultCatalog,
					SourceURL:      "https://git.example/catalog",
					Editable:       false,
					Manifest: types.MCPServerCatalogEntryManifest{
						Name:    "Git Entry",
						Runtime: types.RuntimeRemote,
					},
				},
				Status: v1.MCPServerCatalogEntryStatus{
					ToolPreview: []types.MCPServerTool{{Name: "live_tool", Description: "Observed"}},
				},
			},
			&v1.MCPServerCatalogEntry{
				Name: "owned-entry", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName: system.DefaultCatalog,
					Editable:       true,
					Manifest: types.MCPServerCatalogEntryManifest{
						Name:        "Owned Entry",
						Runtime:     types.RuntimeRemote,
						ToolPreview: []types.MCPServerTool{{Name: "spec_tool", Description: "From spec"}},
					},
				},
				Status: v1.MCPServerCatalogEntryStatus{
					ToolPreview: []types.MCPServerTool{{Name: "stale_status_tool", Description: "Stale"}},
				},
			},
		).Build()
	caller := &user.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleOwner.Groups()}}
	req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, storage, nil, nil)

	_, got, err := getCatalogEntry(req.Context(), nil, getInput{ID: "git-entry"})
	require.NoError(t, err)
	require.True(t, got.ToolPreviewAvailable)
	require.Equal(t, []toolSummary{{Name: "live_tool", Description: "Observed"}}, got.Tools)
	require.Nil(t, got.Manifest.ToolPreview)

	_, got, err = getCatalogEntry(req.Context(), nil, getInput{ID: "owned-entry"})
	require.NoError(t, err)
	require.True(t, got.ToolPreviewAvailable)
	require.Equal(t, []toolSummary{{Name: "spec_tool", Description: "From spec"}}, got.Tools)
}

func (fakeUsers) Users(context.Context, gatewaytypes.UserQuery) ([]gatewaytypes.User, error) {
	disabledAt := time.Now()
	return []gatewaytypes.User{
		{ID: 1, Email: "alice@example.com", DisplayName: "Alice", Role: types.RoleBasic},
		{ID: 2, Email: "bob@example.com", DisplayName: "Bob", Role: types.RoleBasic, DisabledAt: &disabledAt},
	}, nil
}

func (fakeUsers) GetUserGroupMemberships(context.Context, []uint) (map[uint][]string, error) {
	return nil, nil
}

func (fakeUsers) ResolveUserEffectiveRolesBulk(context.Context, []gatewaytypes.User, map[uint][]string) (map[uint]types.Role, error) {
	return map[uint]types.Role{1: types.RoleAdmin, 2: types.RoleBasic}, nil
}

func (fakeUsers) SCIMManagedUsers(context.Context, []uint) (map[uint]struct{}, error) {
	return nil, nil
}

func (fakeUsers) RecoveryUsers(context.Context) (map[uint]struct{}, error) {
	return nil, nil
}

func TestSearchUsersTool(t *testing.T) {
	caller := &user.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}
	req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, nil, fakeUsers{}, nil)

	_, got, err := searchUsers(req.Context(), nil, searchInput{})
	require.NoError(t, err)
	require.Equal(t, userList{Items: []userItem{
		{ID: "1", SubjectType: "user", DisplayName: "Alice", Email: "alice@example.com", Roles: types.RoleAdmin.RoleGroups()},
		{ID: "2", SubjectType: "user", DisplayName: "Bob", Email: "bob@example.com", Roles: types.RoleBasic.RoleGroups(), Disabled: true},
	}}, got)

	// Without a gateway the tool errors instead of panicking.
	req = WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, nil, nil, nil)
	_, _, err = searchUsers(req.Context(), nil, searchInput{})
	require.EqualError(t, err, "failed to search users")
}

func (f fakeProviders) GetConfiguredAuthProvider(context.Context) (string, error) { return f.name, nil }

func (fakeProviders) URLForAuthProvider(context.Context, string, string) (url.URL, error) {
	return url.URL{}, nil
}

func (fakeProviders) GroupIDPrefixForAuthProvider(context.Context, string, string) (string, error) {
	return "github/", nil
}

func (fakeGroups) ListAuthGroups(context.Context, string, string, string, gclient.ListAuthGroupsOptions) (gclient.ListAuthGroupsResult, error) {
	return gclient.ListAuthGroupsResult{Groups: []gatewaytypes.Group{{ID: "github/1", Name: "eng"}}, Degraded: true}, nil
}

func (resetGroups) ListAuthGroups(context.Context, string, string, string, gclient.ListAuthGroupsOptions) (gclient.ListAuthGroupsResult, error) {
	return gclient.ListAuthGroupsResult{Reset: true}, nil
}

func TestSearchGroupsTool(t *testing.T) {
	caller := &user.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}
	req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, nil, nil, fakeGroups{})

	_, got, err := searchGroups(fakeProviders{name: "p"})(req.Context(), nil, searchInput{Query: "eng"})
	require.NoError(t, err)
	require.Equal(t, groupList{Items: []groupItem{{ID: "github/1", Name: "eng", SubjectType: "group"}}, Degraded: true}, got)

	// The restart advice reaches the agent instead of the generic failure.
	resetReq := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, nil, nil, resetGroups{})
	_, _, err = searchGroups(fakeProviders{name: "p"})(resetReq.Context(), nil, searchInput{Query: "eng"})
	require.EqualError(t, err, "the auth provider restarted the group listing; narrow the query and try again")

	// Without a gateway or provider locator the tool errors instead of panicking.
	_, _, err = searchGroups(nil)(req.Context(), nil, searchInput{})
	require.EqualError(t, err, "failed to search groups")
	req = WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, nil, nil, nil)
	_, _, err = searchGroups(fakeProviders{})(req.Context(), nil, searchInput{})
	require.EqualError(t, err, "failed to search groups")
}

func TestSearchVMCPs(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
		&v1.VMCP{
			Name: "git", Namespace: system.DefaultNamespace,
			Spec: v1.VMCPSpec{
				SourceURL: "https://git.example/vmcps",
				Manifest: types.VMCPManifest{
					DisplayName: "Engineering",
					Components:  []types.VMCPComponent{{Name: "GitHub"}},
					Profiles:    []types.VMCPProfile{{Name: "devs"}},
				},
			},
		},
		&v1.VMCP{
			Name: "mine", Namespace: system.DefaultNamespace,
			Spec: v1.VMCPSpec{UserID: "7", Manifest: types.VMCPManifest{DisplayName: "Scratch"}},
		},
	).Build()
	caller := &user.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleOwner.Groups()}}
	req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, storage, nil, nil)

	_, got, err := searchVMCPs(req.Context(), nil, searchInput{Query: "eng"})
	require.NoError(t, err)
	require.Equal(t, []vmcpItem{{
		ID:             "git",
		DisplayName:    "Engineering",
		GitManaged:     true,
		SourceURL:      "https://git.example/vmcps",
		ComponentNames: []string{"GitHub"},
		ProfileNames:   []string{"devs"},
	}}, got.Items)

	_, got, err = searchVMCPs(req.Context(), nil, searchInput{})
	require.NoError(t, err)
	require.Len(t, got.Items, 2)
	for _, item := range got.Items {
		require.Equal(t, item.ID == "mine", item.Personal)
	}
}

func TestGetVMCP(t *testing.T) {
	profile := types.VMCPProfile{
		ID:       "vp1a",
		Name:     "devs",
		Subjects: []types.Subject{{Type: types.SubjectTypeGroup, ID: "g1"}},
		Permissions: types.VMCPProfilePermissions{
			AllowedComponents: map[string]types.VMCPComponentSet{"c1": {AllowedTools: []string{"create_issue"}}},
		},
	}
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(&v1.MCPServerCatalogEntry{
		Name: "git-entry", Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: system.DefaultCatalog,
			SourceURL:      "https://git.example/catalog/",
			Manifest:       types.MCPServerCatalogEntryManifest{Name: "Jira", EntryKey: "jira"},
		},
	}, &v1.VMCP{
		// Built in the UI, so catalog sync stored no references.
		Name: "ui", Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
			DisplayName: "UI",
			Components: []types.VMCPComponent{
				{ID: "c1", Name: "Jira", MCPServerCatalogEntryID: "git-entry"},
				{ID: "c2", Name: "Gone", MCPServerCatalogEntryID: "deleted-entry"},
			},
		}},
	}, &v1.VMCP{
		Name: "v", Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			ComponentCatalogReferences: map[string]string{"c1": "src::github"},
			Manifest: types.VMCPManifest{
				DisplayName: "V",
				Icon:        "https://example.com/v.svg",
				Components: []types.VMCPComponent{{
					ID:   "c1",
					Name: "GitHub",
					CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{
						Config: []types.MCPConfig{{Key: "TOKEN", Sensitive: true}},
					}},
					Configuration: []types.VMCPConfigurationPolicy{
						{Key: "TOKEN", Policy: types.VMCPConfigurationPolicyFixed, Value: "x"},
						{Key: "ORG", Policy: types.VMCPConfigurationPolicyFixed},
						{Key: "BOUND", Policy: types.VMCPConfigurationPolicyFixed, SecretBinding: &types.MCPSecretBinding{Name: "s", Key: "k"}},
						{Key: "USER", Policy: types.VMCPConfigurationPolicyUserAllowed},
					},
				}},
				Profiles: []types.VMCPProfile{profile},
			},
		},
	}).Build()
	caller := &user.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleOwner.Groups()}}
	req := WithRequestAccess(httptest.NewRequest(http.MethodPost, "/", nil), caller, storage, nil, nil)

	_, got, err := getVMCP(req.Context(), nil, getVMCPInput{ID: "v"})
	require.NoError(t, err)
	out, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(out), "catalogEntry")
	require.NotContains(t, string(out), `"value"`)
	require.NotContains(t, string(out), `"x"`)
	require.Len(t, got.Components, 1)
	require.Equal(t, "src::github", got.Components[0].CatalogReference)
	want := map[string]bool{"TOKEN": true, "ORG": true, "BOUND": false, "USER": false}
	require.Len(t, got.Components[0].Configuration, len(want))
	for _, c := range got.Components[0].Configuration {
		require.Equal(t, want[c.Key], c.ValueSuppliedOutOfBand, c.Key)
	}
	require.Equal(t, []types.VMCPProfile{profile}, got.Profiles)
	require.Equal(t, "https://example.com/v.svg", got.Icon)

	// Without a stored reference, the reference is built from the component's catalog entry, as catalog sync does.
	_, got, err = getVMCP(req.Context(), nil, getVMCPInput{ID: "ui"})
	require.NoError(t, err)
	require.Len(t, got.Components, 2)
	require.Equal(t, "git.example/catalog::jira", got.Components[0].CatalogReference)
	require.Empty(t, got.Components[1].CatalogReference)

	_, _, err = getVMCP(req.Context(), nil, getVMCPInput{ID: "nope"})
	require.ErrorContains(t, err, "not found")
}
