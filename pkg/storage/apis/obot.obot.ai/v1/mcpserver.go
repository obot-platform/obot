package v1

import (
	"slices"
	"strconv"

	"github.com/obot-platform/nah/pkg/fields"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/system"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	// MCPServerOAuthRouteAnnotation records the route ("direct" or a tunnel name) of a remote server whose OAuth
	// grants are current, so a later route change can delete the grants obtained through the old route.
	MCPServerOAuthRouteAnnotation = "obot.ai/oauth-route"
	// VMCPOAuthRoutesAnnotation records, as a JSON map of component ID to route, the route of each remote component of
	// a shared vMCP whose preconfigured OAuth grant is current, so a later route change can delete that grant.
	VMCPOAuthRoutesAnnotation = "obot.ai/oauth-routes"
)

var (
	_ fields.Fields = (*MCPServer)(nil)
	_ DeleteRefs    = (*MCPServer)(nil)
)

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type MCPServer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   MCPServerSpec   `json:"spec"`
	Status MCPServerStatus `json:"status"`
}

type MCPServerSpec struct {
	Manifest types.MCPServerManifest `json:"manifest"`
	// List of tool names that are known to not work well in Obot.
	UnsupportedTools []string `json:"unsupportedTools,omitempty"`
	// Alias is a user-defined display label for this MCP server.
	// For personal servers, it is user-managed. For catalog/workspace servers, it labels the shared deployment.
	Alias string `json:"alias,omitempty"`
	// UserID is the user that created this server.
	UserID string `json:"userID,omitempty"`
	// SharedWithinMCPCatalogName is a deprecated field. It is renamed to MCPCatalogID.
	// Deprecated: Use MCPCatalogID instead. This field is still populated for backward compatibility, but should not be set on new MCP servers.
	SharedWithinMCPCatalogName string `json:"sharedWithinMCPCatalogName,omitempty"`
	// MCPCatalogID contains the name of the MCPCatalog inside of which this server was directly created by the admin, if there is one.
	MCPCatalogID string `json:"mcpCatalogID,omitempty"`
	// MCPServerCatalogEntryName contains the name of the MCPServerCatalogEntry from which this MCP server was created, if there is one.
	MCPServerCatalogEntryName string `json:"mcpServerCatalogEntryName,omitempty"`
	// NeedsURL indicates whether the server's URL needs to be updated to match the catalog entry.
	NeedsURL bool `json:"needsURL,omitempty"`
	// PreviousURL contains the URL of the server before it was updated to match the catalog entry.
	PreviousURL string `json:"previousURL,omitempty"`
	// PowerUserWorkspaceID contains the name of the PowerUserWorkspace that owns this MCP server, if there is one.
	PowerUserWorkspaceID string `json:"powerUserWorkspaceID,omitempty"`
	// Template indicates whether this MCP server is a template server.
	// Template servers are hidden from user views and are used for creating project instances.
	Template bool `json:"template,omitempty"`
	// CompositeName is the name of the composite server that this MCP server is a component of, if there is one.
	CompositeName string `json:"compositeName,omitempty"`
	// NanobotAgentID is the name of the Obot Agent that created this MCP server, if there is one.
	// Obot Agents were removed; this is only read to delete the MCP servers they left behind.
	NanobotAgentID string `json:"nanobotAgentID,omitempty"`
	// VMCPInstanceID is the VMCPInstance that owns this component server, if there is one.
	VMCPInstanceID string `json:"vmcpInstanceID,omitempty"`
	// VMCPID owns a shared component server, mutually exclusive with VMCPInstanceID.
	VMCPID string `json:"vmcpID,omitempty"`
	// VMCPComponentID identifies the VMCP component whose cached catalog entry was used to create this server.
	VMCPComponentID string `json:"vmcpComponentID,omitempty"`
}

type MCPServerStatus struct {
	// VMCPStaticConfigurationHash is the VMCP static configuration hash last copied to this server's credential.
	VMCPStaticConfigurationHash string `json:"vmcpStaticConfigurationHash,omitempty"`
	// VMCPUserConfigurationHash is the VMCP instance user configuration hash last copied to this server's credential.
	VMCPUserConfigurationHash string `json:"vmcpUserConfigurationHash,omitempty"`
	// VMCPSnapshotHash is the component catalog entry snapshot digest this server's credential and
	// resolved remote URL were last synced for. The owning VMCP controllers rebuild Spec.Manifest
	// from the snapshot without touching the configuration hashes, so this records that rebuild.
	VMCPSnapshotHash string `json:"vmcpSnapshotHash,omitempty"`
	// MCPCatalogID is the catalog ID of the catalog entry that this MCP server is based on.
	MCPCatalogID string `json:"mcpCatalogID,omitempty"`
	// MCPServerInstanceUserCount contains the number of unique users with server instances pointing to this MCP server.
	MCPServerInstanceUserCount *int `json:"mcpInstanceUserCount,omitempty"`
	// DeploymentStatus indicates the overall status of the MCP server deployment (Available, Progressing, Unavailable, Needs Attention, Shutdown, Unknown).
	DeploymentStatus string `json:"deploymentStatus,omitempty"`
	// DeploymentAvailableReplicas is the number of available replicas in the deployment.
	DeploymentAvailableReplicas *int32 `json:"deploymentAvailableReplicas,omitempty"`
	// DeploymentReadyReplicas is the number of ready replicas in the deployment.
	DeploymentReadyReplicas *int32 `json:"deploymentReadyReplicas,omitempty"`
	// DeploymentReplicas is the desired number of replicas in the deployment.
	DeploymentReplicas *int32 `json:"deploymentReplicas,omitempty"`
	// DeploymentConditions contains key deployment conditions that indicate deployment health.
	DeploymentConditions []DeploymentCondition `json:"deploymentConditions,omitempty"`
	// K8sSettingsHash contains the hash of K8s settings (affinity, tolerations, resources) this server was deployed with.
	// This field is only populated for servers running in Kubernetes runtime.
	// For Docker, local, or remote runtimes, this field is omitted entirely.
	K8sSettingsHash string `json:"k8sSettingsHash,omitempty"`
	// NeedsK8sUpdate indicates whether this server needs redeployment with new K8s settings
	NeedsK8sUpdate bool `json:"needsK8sUpdate,omitempty"`
	// ObservedCompositeManifestHash is the hash of the server's manifest the last time all component servers were updated to match the composite server.
	// This field is only populated for composite MCP servers.
	ObservedCompositeManifestHash string `json:"observedCompositeManifestHash,omitempty"`
	// OAuthCredentialConfigured indicates whether OAuth credentials have been configured
	// for this server's catalog entry. Only relevant for remote servers that require static OAuth.
	OAuthCredentialConfigured bool   `json:"oauthCredentialConfigured,omitempty"`
	OAuthCredentialCheckHash  string `json:"oauthCredentialCheckHash,omitempty"`
	// UnresolvedSecretBindings contains the config keys bound to a Kubernetes Secret
	// that could not be resolved because the Secret or key is missing, empty, or not allowed.
	UnresolvedSecretBindings []string `json:"unresolvedSecretBindings,omitempty"`
	// SecretBindingsCheckHash identifies the secret bindings and allow label that
	// UnresolvedSecretBindings was computed from. It is empty when the server has no bindings.
	SecretBindingsCheckHash string `json:"secretBindingsCheckHash,omitempty"`
	// OAuthMetadata contains discovered OAuth metadata for remote MCP servers.
	OAuthMetadata *OAuthMetadata `json:"oauthMetadata,omitempty"`
	// UserHasAuthenticated indicates whether the user has authenticated with the third-party OAuth provider.
	UserHasAuthenticated bool `json:"userHasAuthenticated,omitempty"`
	// LastOAuthMetadataSync is the time of the last OAuth metadata sync attempt.
	LastOAuthMetadataSync metav1.Time `json:"lastOAuthMetadataSync,omitzero"`
	// LastRequestTime is the time of the last request to the server, in 15 minute granularity.
	LastRequestTime metav1.Time `json:"lastRequestTime,omitzero"`
	// Idle is nil while the server is in use, false while idle shutdown is stopping it (or retrying a failed stop),
	// and true once it is stopped. Watches are refused from the moment shutdown begins, so one that reconnects as
	// the server stops can't start it again.
	Idle *bool `json:"idle,omitempty"`
}

type OAuthMetadata struct {
	ProtectedResourceURL              string               `json:"protectedResourceUrl,omitempty"`
	AuthorizationServerURL            string               `json:"authorizationServerUrl,omitempty"`
	ProtectedResourceMetadata         runtime.RawExtension `json:"protectedResourceMetadata"`
	AuthorizationServerMetadata       runtime.RawExtension `json:"authorizationServerMetadata"`
	ClientRegistration                runtime.RawExtension `json:"clientRegistration"`
	DynamicClientRegistration         bool                 `json:"dynamicClientRegistration,omitempty"`
	ClientIDMetadataDocumentSupported bool                 `json:"clientIdMetadataDocumentSupported,omitempty"`
}

type DeploymentCondition struct {
	// Type of deployment condition.
	Type appsv1.DeploymentConditionType `json:"type"`
	// Last time the condition transitioned from one status to another.
	LastTransitionTime metav1.Time `json:"lastTransitionTime"`
	// Last time the condition was updated.
	LastUpdateTime metav1.Time `json:"lastUpdateTime"`
	// Status of the condition, one of True, False, Unknown.
	Status corev1.ConditionStatus `json:"status"`
	// The reason for the condition's last transition.
	Reason string `json:"reason,omitempty" protobuf:"bytes,4,opt,name=reason"`
	// A human readable message indicating details about the transition.
	Message string `json:"message,omitempty" protobuf:"bytes,5,opt,name=message"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type MCPServerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`

	Items []MCPServer `json:"items"`
}

// CredentialContext scopes configuration to the owning vMCP, vMCP instance,
// catalog, or workspace. Personal servers use the supplied user ID.
func (in *MCPServer) CredentialContext(userID string) string {
	var owner string
	switch {
	case in.Spec.VMCPID != "":
		owner = in.Spec.VMCPID
	case in.Spec.VMCPInstanceID != "":
		owner = in.Spec.VMCPInstanceID
	case in.Spec.IsCatalogServer():
		owner = in.Spec.MCPCatalogID
	case in.Spec.IsPowerUserWorkspaceServer():
		owner = in.Spec.PowerUserWorkspaceID
	default:
		owner = userID
	}

	return owner + "-" + in.Name
}

func (in *MCPServer) Has(field string) (exists bool) {
	return slices.Contains(in.FieldNames(), field)
}

func (in *MCPServer) Get(field string) (value string) {
	switch field {
	case "spec.userID":
		return in.Spec.UserID
	case "spec.mcpServerCatalogEntryName":
		return in.Spec.MCPServerCatalogEntryName
	case "spec.mcpCatalogID":
		return in.Spec.MCPCatalogID
	case "spec.powerUserWorkspaceID":
		return in.Spec.PowerUserWorkspaceID
	case "spec.template":
		return strconv.FormatBool(in.Spec.Template)
	case "spec.compositeName":
		return in.Spec.CompositeName
	case "spec.vmcpInstanceID":
		return in.Spec.VMCPInstanceID
	case "spec.vmcpID":
		return in.Spec.VMCPID
	case "spec.vmcpComponentID":
		return in.Spec.VMCPComponentID
	case "spec.manifest.runtime":
		return string(in.Spec.Manifest.Runtime)
	}
	return ""
}

func (in *MCPServer) FieldNames() []string {
	return []string{
		"spec.userID",
		"spec.mcpServerCatalogEntryName",
		"spec.mcpCatalogID",
		"spec.powerUserWorkspaceID",
		"spec.template",
		"spec.compositeName",
		"spec.vmcpInstanceID",
		"spec.vmcpID",
		"spec.vmcpComponentID",
		"spec.manifest.runtime",
	}
}

func (in *MCPServer) DeleteRefs() []Ref {
	refs := []Ref{
		{ObjType: &MCPCatalog{}, Name: in.Spec.MCPCatalogID},
		{ObjType: &PowerUserWorkspace{}, Name: in.Spec.PowerUserWorkspaceID},
		{ObjType: &MCPServer{}, Name: in.Spec.CompositeName},
		{ObjType: &VMCPInstance{}, Name: in.Spec.VMCPInstanceID},
		{ObjType: &VMCP{}, Name: in.Spec.VMCPID},
	}
	if in.Spec.CompositeName == "" && in.Spec.VMCPComponentID == "" {
		// Only garbage collect an MCP server when the catalog entry is deleted if it's not a component of a composite or vMCP server.
		// Component MCP servers get their manifest from the composite catalog entry instead.
		refs = append(refs, Ref{ObjType: &MCPServerCatalogEntry{}, Name: in.Spec.MCPServerCatalogEntryName})
	}
	return refs
}

func (in *MCPServer) ValidConnectURLs(base string) []string {
	return []string{system.MCPConnectURL(base, in.Name)}
}

// IsSingleUser returns true if this is a single-user MCP server.
func (s MCPServerSpec) IsSingleUser() bool {
	return s.VMCPInstanceID != ""
}

// IsMultiUser returns true if this is a multi-user MCP server.
func (s MCPServerSpec) IsMultiUser() bool {
	return s.VMCPID != ""
}

// IsOwnedBy returns true if the given user created this server and it is not
// an admin-deployed catalog server. Covers personal and workspace servers, and the
// dedicated component servers of a user's vMCP instance.
//
// A vMCP's shared component server is owned by no one: its UserID is only the vMCP's
// creator, and treating them as its owner would let them reach every component, with
// the vMCP's preconfigured OAuth, whatever their profiles grant.
func (s MCPServerSpec) IsOwnedBy(userID string) bool {
	return s.UserID == userID && !s.IsCatalogServer() && s.VMCPID == ""
}

// IsCatalogServer returns true if this server is owned by a catalog (admin-deployed multi-user server).
func (s MCPServerSpec) IsCatalogServer() bool {
	return s.VMCPComponentID == "" && s.MCPCatalogID != ""
}

// IsPowerUserWorkspaceServer returns true if this server is owned by a PowerUserWorkspace.
func (s MCPServerSpec) IsPowerUserWorkspaceServer() bool {
	return s.PowerUserWorkspaceID != ""
}
