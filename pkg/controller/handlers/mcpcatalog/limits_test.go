package mcpcatalog

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/obot-platform/nah/pkg/apply"
	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// applier embeds apply.Apply under a name that doesn't collide with its Apply method.
type applier = apply.Apply

// limitedApply applies objects like storage with a compute limit: an apply that includes a vMCP in refuse fails as a
// whole, and failWith fails every apply. With client set, it applies through the catalog's apply on that client, and
// like storage allows a refused vMCP's write that keeps its stored components.
type limitedApply struct {
	applier
	client   kclient.Client
	refuse   []string
	failWith error
	// failKept fails a refused vMCP's write that keeps its stored components.
	failKept error
	applied  []string
}

func (a *limitedApply) Apply(ctx context.Context, owner kclient.Object, objs ...kclient.Object) error {
	if a.failWith != nil {
		return a.failWith
	}
	for _, obj := range objs {
		if vmcp, ok := obj.(*v1.VMCP); ok && slices.Contains(a.refuse, obj.GetName()) {
			if !a.keepsComponents(ctx, vmcp) {
				return &apierrors.StatusError{ErrStatus: metav1.Status{
					Code:    http.StatusPaymentRequired,
					Message: "There isn't room in the plan for this.",
				}}
			}
			if a.failKept != nil {
				return a.failKept
			}
		}
	}
	for _, obj := range objs {
		a.applied = append(a.applied, obj.GetName())
	}
	if a.client == nil {
		return nil
	}
	return apply.New(a.client).WithOwnerSubContext("catalog-"+owner.GetName()).WithNoPrune().Apply(ctx, owner, objs...)
}

func (a *limitedApply) keepsComponents(ctx context.Context, vmcp *v1.VMCP) bool {
	if a.client == nil {
		return false
	}
	var stored v1.VMCP
	if err := a.client.Get(ctx, kclient.ObjectKeyFromObject(vmcp), &stored); err != nil {
		return false
	}
	return equality.Semantic.DeepEqual(stored.Spec.Manifest.Components, vmcp.Spec.Manifest.Components)
}

func TestApplyWithinLimits(t *testing.T) {
	vmcp := func(name, sourceURL string) *v1.VMCP {
		return &v1.VMCP{
			Name: name,
			Spec: v1.VMCPSpec{
				SourceURL: sourceURL,
			},
		}
	}
	objs := []kclient.Object{
		&v1.MCPServerCatalogEntry{Name: "entry"},
		vmcp("fits", "https://example.com/a"),
		vmcp("too-big", "https://example.com/a"),
		vmcp("also-too-big", "https://example.com/b"),
	}
	failure := errors.New("storage is down")

	for _, tt := range []struct {
		name        string
		refuse      []string
		failWith    error
		wantApplied []string
		wantRefused map[string]string
		wantErr     error
	}{
		{
			name:        "everything fits",
			wantApplied: []string{"entry", "fits", "too-big", "also-too-big"},
		},
		{
			name:        "vMCPs that don't fit are left out and reported by source",
			refuse:      []string{"too-big", "also-too-big"},
			wantApplied: []string{"entry", "fits"},
			wantRefused: map[string]string{
				"https://example.com/a": "vMCP too-big: There isn't room in the plan for this.",
				"https://example.com/b": "vMCP also-too-big: There isn't room in the plan for this.",
			},
		},
		{
			name:     "any other failure fails the apply",
			failWith: failure,
			wantErr:  failure,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := &limitedApply{
				refuse:   tt.refuse,
				failWith: tt.failWith,
			}

			refused, err := applyWithinLimits(t.Context(), newCatalogFakeClient(), app, &v1.MCPCatalog{}, objs)
			require.ErrorIs(t, err, tt.wantErr)
			require.Equal(t, tt.wantApplied, app.applied)
			if len(tt.wantRefused) == 0 {
				require.Empty(t, refused)
			} else {
				require.Equal(t, tt.wantRefused, refused)
			}
		})
	}
}

func TestApplyWithinLimitsAppliesGitAccessWhenRefused(t *testing.T) {
	everyone, user42 := types.Subject{Type: types.SubjectTypeSelector, ID: "*"}, types.Subject{Type: types.SubjectTypeUser, ID: "42"}
	desired := func(name string, subject types.Subject, tools []types.ToolOverride, references map[string]string) *v1.VMCP {
		return &v1.VMCP{
			Name:      "too-big",
			Namespace: testCatalog().Namespace,
			Spec: v1.VMCPSpec{
				SourceURL: "https://example.com/a",
				Manifest: types.VMCPManifest{
					DisplayName: "Bundle",
					Components:  []types.VMCPComponent{{ID: "search", Name: name, MCPServerCatalogEntryID: "entry", ToolOverrides: tools}},
					Profiles: []types.VMCPProfile{{
						Name:        "readers",
						Subjects:    []types.Subject{subject},
						Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
					}},
				},
				ComponentCatalogReferences: references,
			},
		}
	}
	references := map[string]string{"search": "src::search"}
	find := []types.ToolOverride{{Name: "find", Enabled: true}, {Name: "fetch", Enabled: true}}
	tests := []struct {
		name string
		// deployed is the stored vMCP, applied before the refused update.
		deployed *v1.VMCP
		update   *v1.VMCP
		failKept error
		// wantError is part of the sync error that explains why access was not applied, if it was not.
		wantError string
		// wantNote is part of the sync error that explains an access change that applied only in part.
		wantNote  string
		wantTools []types.ToolOverride
	}{
		{
			name:      "profile change",
			deployed:  desired("Search", everyone, nil, references),
			update:    desired("Bigger", user42, nil, references),
			wantTools: nil,
		},
		{
			name:     "a vMCP stored before catalog references",
			deployed: desired("Search", everyone, nil, nil),
			update:   desired("Bigger", user42, nil, references),
		},
		{
			// The tool flag change counts as a server change and is refused, but the revocation applies.
			name:      "profile and tool flag change",
			deployed:  desired("Search", everyone, find, references),
			update:    desired("Bigger", user42, []types.ToolOverride{{Name: "find", Enabled: true}, {Name: "fetch", Enabled: false}}, references),
			wantTools: find,
			wantNote:  "tool access changes from Git wait for room in the plan",
		},
		{
			name:      "a failed access write is reported, not fatal",
			deployed:  desired("Search", everyone, nil, references),
			update:    desired("Bigger", user42, nil, references),
			failKept:  errors.New("conflict"),
			wantError: "access changes from Git were not applied: conflict",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			catalog := testCatalog()
			client := newCatalogFakeClient(catalog)
			app := &limitedApply{client: client}
			_, err := applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{tt.deployed})
			require.NoError(t, err)

			app.refuse, app.failKept = []string{"too-big"}, tt.failKept
			later := &v1.VMCP{Name: "later", Namespace: catalog.Namespace, Spec: v1.VMCPSpec{SourceURL: "https://example.com/a"}}
			refused, err := applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{tt.update, later})
			require.NoError(t, err)
			require.Contains(t, refused["https://example.com/a"], "There isn't room in the plan for this.")
			require.Contains(t, app.applied, "later", "a refused vMCP does not stop the others")

			var stored v1.VMCP
			require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: catalog.Namespace, Name: "too-big"}, &stored))
			require.Equal(t, "Search", stored.Spec.Manifest.Components[0].Name)
			require.Equal(t, tt.wantTools, stored.Spec.Manifest.Components[0].ToolOverrides)
			if tt.wantError != "" {
				require.Contains(t, refused["https://example.com/a"], tt.wantError)
				require.Equal(t, []types.Subject{everyone}, stored.Spec.Manifest.Profiles[0].Subjects)
				return
			}
			require.Equal(t, []types.Subject{user42}, stored.Spec.Manifest.Profiles[0].Subjects)
			require.True(t, stored.Spec.Manifest.Profiles[0].Permissions.AllowAllComponents, "the deployed component is still Git's")
			require.Equal(t, map[string]string{"": "There isn't room in the plan for this."}, stored.Spec.ComponentUpdateErrors, "the access write records the refusal")
			if tt.wantNote != "" {
				require.Contains(t, refused["https://example.com/a"], tt.wantNote)
			} else {
				require.NotContains(t, refused["https://example.com/a"], "access changes")
			}
		})
	}
}

func TestApplyWithinLimitsGrantsOnlyDeployedToolsWhenRefused(t *testing.T) {
	catalog := testCatalog()
	client := newCatalogFakeClient(catalog)
	desired := func(name string, fetch bool) *v1.VMCP {
		return &v1.VMCP{
			Name:      "too-big",
			Namespace: catalog.Namespace,
			Spec: v1.VMCPSpec{
				SourceURL: "https://example.com/a",
				Manifest: types.VMCPManifest{
					DisplayName: "Bundle",
					Components: []types.VMCPComponent{{
						ID:                      "search",
						Name:                    name,
						MCPServerCatalogEntryID: "entry",
						ToolOverrides:           []types.ToolOverride{{Name: "find", Enabled: true}, {Name: "fetch", Enabled: fetch}},
					}},
					Profiles: []types.VMCPProfile{{
						Name:     "readers",
						Subjects: []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}},
						Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{
							"search": {AllowedTools: []string{"fetch"}},
						}},
					}},
				},
				ComponentCatalogReferences: map[string]string{"search": "src::search"},
			},
		}
	}
	deployed := desired("Search", false)
	deployed.Spec.Manifest.Profiles[0].Permissions.AllowedComponents["search"] = types.VMCPComponentSet{AllowedTools: []string{"find"}}
	app := &limitedApply{client: client}
	_, err := applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{deployed})
	require.NoError(t, err)

	// Git enables fetch and grants only it. The tool flag change is refused, so fetch stays
	// disabled on the deployed component, and the grant of it grants nothing rather than every tool.
	app.refuse = []string{"too-big"}
	refused, err := applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{desired("Bigger", true)})
	require.NoError(t, err)
	require.Contains(t, refused["https://example.com/a"], "tool access changes from Git wait for room in the plan")
	var stored v1.VMCP
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: catalog.Namespace, Name: "too-big"}, &stored))
	require.Equal(t, deployed.Spec.Manifest.Components[0].ToolOverrides, stored.Spec.Manifest.Components[0].ToolOverrides)
	require.Equal(t, map[string]types.VMCPComponentSet{"search": {AllowedTools: []string{}}}, stored.Spec.Manifest.Profiles[0].Permissions.AllowedComponents)
}

func TestApplyWithinLimitsRefusedNewVMCPHasNoAccessWrite(t *testing.T) {
	catalog := testCatalog()
	client := newCatalogFakeClient(catalog)
	app := &limitedApply{client: client, refuse: []string{"too-big"}}
	vmcp := &v1.VMCP{Name: "too-big", Namespace: catalog.Namespace, Spec: v1.VMCPSpec{SourceURL: "https://example.com/a"}}

	refused, err := applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{vmcp})
	require.NoError(t, err)
	require.Contains(t, refused["https://example.com/a"], "There isn't room in the plan for this.")
	require.NotContains(t, refused["https://example.com/a"], "access changes")
	require.True(t, apierrors.IsNotFound(client.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &v1.VMCP{})))
}

func TestApplyWithinLimitsRecordsRefusalOnDeployedVMCP(t *testing.T) {
	catalog := testCatalog()
	client := newCatalogFakeClient(catalog)
	desired := func(name string) *v1.VMCP {
		return &v1.VMCP{
			Name:      "too-big",
			Namespace: catalog.Namespace,
			Spec: v1.VMCPSpec{
				SourceURL: "https://example.com/a",
				Manifest: types.VMCPManifest{
					DisplayName: "Bundle",
					Components:  []types.VMCPComponent{{ID: "search", Name: name}},
				},
			},
		}
	}
	app := &limitedApply{client: client, refuse: []string{"too-big"}}
	get := func() v1.VMCP {
		t.Helper()
		var stored v1.VMCP
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: catalog.Namespace, Name: "too-big"}, &stored))
		return stored
	}

	// Deploy through the catalog's apply, which stores the vMCP as catalog-owned.
	app.refuse = nil
	_, err := applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{desired("Search")})
	require.NoError(t, err)
	app.refuse = []string{"too-big"}

	// An update that grows the vMCP is refused. The deployed vMCP stays and records why.
	refused, err := applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{desired("Bigger")})
	require.NoError(t, err)
	require.Contains(t, refused["https://example.com/a"], "There isn't room in the plan for this.")
	stored := get()
	require.Equal(t, "Search", stored.Spec.Manifest.Components[0].Name)
	require.Equal(t, map[string]string{"": "There isn't room in the plan for this."}, stored.Spec.ComponentUpdateErrors)

	// A later successful sync, which no longer sets the reason, clears it.
	_, err = applyWithinLimits(t.Context(), client, app, catalog, []kclient.Object{desired("Search")})
	require.NoError(t, err)
	require.Empty(t, get().Spec.ComponentUpdateErrors)
}
