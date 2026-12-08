package adminmcp

import (
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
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

	entry.Spec.Manifest.ShortDescription = "Previously stored metadata"
	require.NoError(t, client.Update(ctx, &entry))
	require.NoError(t, EnsureCatalogEntry(ctx, client))
	var persisted v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(ctx, key, &persisted))
	require.Equal(t, entry.Spec, persisted.Spec)
	require.Equal(t, entry.ResourceVersion, persisted.ResourceVersion)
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
