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

			refused, err := applyWithinLimits(t.Context(), app, &v1.MCPCatalog{}, objs)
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

func TestApplyWithinLimitsLeavesRefusedVMCPUnchanged(t *testing.T) {
	catalog := testCatalog()
	client := newCatalogFakeClient(catalog)
	app := &limitedApply{client: client}
	desired := func(name string, subject types.Subject) *v1.VMCP {
		return &v1.VMCP{
			Name:      "too-big",
			Namespace: catalog.Namespace,
			Spec: v1.VMCPSpec{
				SourceURL: "https://example.com/a",
				Manifest: types.VMCPManifest{
					DisplayName: "Bundle",
					Components:  []types.VMCPComponent{{ID: "search", Name: name, MCPServerCatalogEntryID: "entry"}},
					Profiles: []types.VMCPProfile{{
						Name:        "readers",
						Subjects:    []types.Subject{subject},
						Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
					}},
				},
				ComponentCatalogReferences: map[string]string{"search": "src::search"},
			},
		}
	}
	_, err := applyWithinLimits(t.Context(), app, catalog, []kclient.Object{desired("Search", types.Subject{Type: types.SubjectTypeSelector, ID: "*"})})
	require.NoError(t, err)
	var deployed v1.VMCP
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: catalog.Namespace, Name: "too-big"}, &deployed))

	// Git grows the component and narrows the profile. Storage would accept a write that keeps the
	// components, but a refused update leaves the vMCP as deployed until it fits.
	app.refuse, app.applied = []string{"too-big"}, nil
	refused, err := applyWithinLimits(t.Context(), app, catalog, []kclient.Object{desired("Bigger", types.Subject{Type: types.SubjectTypeUser, ID: "42"})})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"https://example.com/a": "vMCP too-big: There isn't room in the plan for this."}, refused)
	require.Empty(t, app.applied)

	var stored v1.VMCP
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(&deployed), &stored))
	require.Equal(t, deployed.Spec, stored.Spec)
}
