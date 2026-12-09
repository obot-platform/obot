package mcpcatalog

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// vmcpSyncFixture is a catalog directory with one catalog entry and one vMCP whose profiles a test writes, synced by
// the catalog handler.
type vmcpSyncFixture struct {
	dir      string
	vmcpPath string
	catalog  *v1.MCPCatalog
	client   kclient.WithWatch
	handler  *Handler
}

func newVMCPSyncFixture(t *testing.T) *vmcpSyncFixture {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(`type: entry
entryKey: search
name: Search
shortDescription: Search
description: Search
icon: icon
runtime: npx
npxConfig:
  package: search
`), 0o600))
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	return &vmcpSyncFixture{
		dir:      dir,
		vmcpPath: filepath.Join(dir, "vmcp.yaml"),
		catalog:  catalog,
		client:   newCatalogFakeClient(catalog),
		handler:  newParseTestHandler(t),
	}
}

// write writes the catalog vMCP with profiles, the YAML of its profiles list.
func (f *vmcpSyncFixture) write(t *testing.T, profiles string) {
	t.Helper()
	require.NoError(t, os.WriteFile(f.vmcpPath, []byte(`type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - name: Search
    id: search
    mcpServerCatalogEntryKey: search
profiles:
`+profiles), 0o600))
}

// sync syncs the catalog, and returns its status and the one vMCP it holds.
func (f *vmcpSyncFixture) sync(t *testing.T) (*v1.MCPCatalog, v1.VMCP) {
	t.Helper()
	current := &v1.MCPCatalog{}
	require.NoError(t, f.client.Get(t.Context(), kclient.ObjectKeyFromObject(f.catalog), current))
	if current.Annotations == nil {
		current.Annotations = map[string]string{}
	}
	current.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
	require.NoError(t, f.client.Update(t.Context(), current))
	require.NoError(t, f.handler.Sync(router.Request{Ctx: t.Context(), Client: f.client, Object: current}, &parseTestResponse{}))
	require.NoError(t, f.client.Get(t.Context(), kclient.ObjectKeyFromObject(f.catalog), current))
	var vmcps v1.VMCPList
	require.NoError(t, f.client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	return current, vmcps.Items[0]
}

func profileIDsByName(vmcp v1.VMCP) map[string]string {
	result := map[string]string{}
	for _, profile := range vmcp.Spec.Manifest.Profiles {
		result[profile.Name] = profile.ID
	}
	return result
}

func TestCatalogSyncVMCPProfileIDs(t *testing.T) {
	f := newVMCPSyncFixture(t)
	f.write(t, `  - name: everyone
    subjects:
      - type: selector
        id: "*"
  - name: pinned
    id: pinned-profile
    subjects:
      - type: group
        id: engineering
`)
	status, first := f.sync(t)
	require.Empty(t, status.Status.SyncErrors)
	require.Equal(t, map[string]string{
		"everyone": vmcpconfig.DerivedProfileID(first.Name, "everyone"),
		"pinned":   "pinned-profile",
	}, profileIDsByName(first))

	// Syncing unchanged YAML keeps every ID.
	status, again := f.sync(t)
	require.Empty(t, status.Status.SyncErrors)
	require.Equal(t, profileIDsByName(first), profileIDsByName(again))

	// Renaming a profile with an explicit ID keeps it; renaming one without makes it a new profile.
	f.write(t, `  - name: all
    subjects:
      - type: selector
        id: "*"
  - name: engineering
    id: pinned-profile
    subjects:
      - type: group
        id: engineering
`)
	status, renamed := f.sync(t)
	require.Empty(t, status.Status.SyncErrors)
	require.Equal(t, map[string]string{
		"all":         vmcpconfig.DerivedProfileID(first.Name, "all"),
		"engineering": "pinned-profile",
	}, profileIDsByName(renamed))

	// Several profiles may name every user, as they always could.
	f.write(t, `  - name: all
    subjects:
      - type: selector
        id: "*"
  - name: engineering
    id: pinned-profile
    subjects:
      - type: selector
        id: "*"
`)
	status, _ = f.sync(t)
	require.Empty(t, status.Status.SyncErrors)
}

// catalogAgent returns the principal of the agent with id, as its authenticator records it.
func catalogAgent(id uint) kuser.Info {
	extra := map[string][]string{}
	principal.RecordKind(extra, types.PrincipalKindAgent)
	uid := principal.Agent(id).String()
	return &kuser.DefaultInfo{Name: uid, UID: uid, Extra: extra}
}

// matchingProfileIDs returns the IDs of the profiles of vmcp that name agent.
func matchingProfileIDs(agent kuser.Info, vmcp v1.VMCP) []string {
	return vmcpconfig.ProfileIDs(vmcpconfig.MatchingProfiles(agent, vmcp.Spec.Manifest.Profiles))
}

// enabledComponentIDs returns the IDs of the components of vmcp that the profiles naming agent grant it.
func enabledComponentIDs(agent kuser.Info, vmcp v1.VMCP) []string {
	ids := []string{}
	for _, component := range vmcpconfig.EnabledComponents(agent, vmcp, vmcpconfig.ComponentsForInstance(vmcp, v1.VMCPInstance{})) {
		ids = append(ids, component.ID)
	}
	return ids
}

// TestCatalogSyncVMCPAgentSubjects checks the agent subjects of catalog vMCPs: a profile may name an agent by ID, and
// grants it; several profiles may name the same agent, which is granted the union of what they grant, as a user is; an
// ID that names no agent of this deployment syncs, and grants no existing agent; and the agent wildcard is a sync
// error that keeps the vMCP as last synced.
func TestCatalogSyncVMCPAgentSubjects(t *testing.T) {
	f := newVMCPSyncFixture(t)
	f.write(t, `  - name: everyone
    subjects:
      - type: selector
        id: "*"
  - name: builder
    id: builder
    subjects:
      - type: agent
        id: "7"
`)
	status, synced := f.sync(t)
	require.Empty(t, status.Status.SyncErrors)
	require.Contains(t, synced.Spec.Manifest.Profiles[1].Subjects, types.Subject{Type: types.SubjectTypeAgent, ID: "7"})
	require.Equal(t, []string{"builder"}, matchingProfileIDs(catalogAgent(7), synced), "the catalog vMCP does not grant the agent it names")
	// The profile for every user grants no agent, and no other agent is named.
	require.Empty(t, matchingProfileIDs(catalogAgent(8), synced))

	// Two profiles name the agent: it syncs, and the agent is granted what either grants.
	f.write(t, `  - name: builder
    id: builder
    subjects:
      - type: agent
        id: "7"
  - name: reviewer
    id: reviewer
    subjects:
      - type: agent
        id: "7"
    vmcpPermissions:
      allowAllComponents: true
`)
	status, synced = f.sync(t)
	require.Empty(t, status.Status.SyncErrors)
	require.Equal(t, []string{"builder", "reviewer"}, matchingProfileIDs(catalogAgent(7), synced))
	require.Equal(t, []string{"search"}, enabledComponentIDs(catalogAgent(7), synced))

	// No agent of this deployment has the ID: the vMCP still syncs, and grants no existing agent.
	f.write(t, `  - name: everyone
    subjects:
      - type: selector
        id: "*"
  - name: builder
    id: builder
    subjects:
      - type: agent
        id: "999999"
`)
	status, synced = f.sync(t)
	require.Empty(t, status.Status.SyncErrors)
	require.Empty(t, matchingProfileIDs(catalogAgent(7), synced))

	// An invalid subject is a sync error that keeps the vMCP as last synced. Which subjects are invalid is
	// TestDecodeVMCPManifestAgentSubjects's (pkg/mcpcatalog). The existing profiles stay in Git, since removing
	// them would be an access reduction that applies despite the error.
	f.write(t, `  - name: everyone
    subjects:
      - type: selector
        id: "*"
  - name: builder
    id: builder
    subjects:
      - type: agent
        id: "999999"
  - name: agents
    subjects:
      - type: agent
        id: "*"
`)
	status, kept := f.sync(t)
	require.Len(t, status.Status.SyncErrors, 1)
	require.Contains(t, status.Status.SyncErrors[f.dir], "agents must be named by ID")
	require.Equal(t, profileIDsByName(synced), profileIDsByName(kept))
}

// TestCatalogVMCPUnassignedAgentIDs checks which agent IDs a catalog vMCP names that no agent has yet, which sync warns
// of: they grant whichever agent gets the ID next. An existing agent's ID, or a deleted one's, which is never reused,
// is not one of them, and the agents are read once, whatever the vMCPs.
func TestCatalogVMCPUnassignedAgentIDs(t *testing.T) {
	h := newParseTestHandler(t)
	kept, err := h.gatewayClient.CreateAgent(t.Context(), gatewaytypes.Agent{DisplayName: "kept"})
	require.NoError(t, err)
	deleted, err := h.gatewayClient.CreateAgent(t.Context(), gatewaytypes.Agent{DisplayName: "deleted"})
	require.NoError(t, err)
	require.NoError(t, h.gatewayClient.DeleteAgent(t.Context(), deleted.ID))
	agentSubject := func(id string) types.Subject { return types.Subject{Type: types.SubjectTypeAgent, ID: id} }
	unassigned := strconv.FormatUint(uint64(deleted.ID+1), 10)

	known := &catalogAgentIDs{}
	require.Empty(t, h.unassignedAgentIDs(t.Context(), known, types.VMCPManifest{Profiles: []types.VMCPProfile{{
		Subjects: []types.Subject{{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}},
	}}}))
	require.False(t, known.loaded, "agents were read for a vMCP that names none")

	require.Equal(t, []string{unassigned}, h.unassignedAgentIDs(t.Context(), known, types.VMCPManifest{Profiles: []types.VMCPProfile{
		{Subjects: []types.Subject{agentSubject(strconv.FormatUint(uint64(kept.ID), 10)), agentSubject(unassigned)}},
		{Subjects: []types.Subject{agentSubject(strconv.FormatUint(uint64(deleted.ID), 10)), agentSubject(unassigned)}},
	}}))
	require.True(t, known.loaded)
}
