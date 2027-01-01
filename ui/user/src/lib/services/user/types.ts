/**
 * Shared API/domain types for the user-facing client.
 *
 * **When editing this file** (including LLM-assisted changes), keep these conventions:
 *
 * 1. **Group by related types** — Organize exports into domain sections with a `// Section name`
 *    header (e.g. `// MCP servers`, `// Audit logs`). Keep related interfaces, types, and enums
 *    together; do not scatter a domain across the file.
 *
 * 2. **Sort alphabetically** —
 *    - Section headers: A–Z by section name.
 *    - Exports within a section: A–Z by symbol name (`export interface`, `export type`, `export enum`).
 *    - Properties on each interface/type: A–Z by field name (unless order is semantically required).
 *
 * 3. **New sections** — Add a section header, place it in alphabetical order among other sections,
 *    and keep all types for that domain inside it.
 */
import type { MCPCatalogEntryServerManifest, MCPConfig, ObotHeader } from '../admin/types';

// Access control rules

export interface AccessControlRuleResource {
	type: 'mcpServerCatalogEntry' | 'mcpServer' | 'selector';
	id: string;
}
export interface AccessControlRuleSubject {
	type: 'user' | 'group' | 'obotGroup' | 'selector' | 'agent';
	id: string;
}
export interface AccessControlRuleManifest {
	id?: string;
	displayName: string;
	subjects?: AccessControlRuleSubject[];
	resources?: AccessControlRuleResource[];
}
export interface AccessControlRule extends Omit<AccessControlRuleManifest, 'id'> {
	id: string;
	created: string;
	deleted?: string;
	links?: Record<string, string>;
	metadata?: Record<string, string>;
	powerUserID?: string;
	powerUserWorkspaceID?: string;
}

// App notifications

export type BannerType = 'info' | 'warning';
export interface AppNotification {
	banner?: {
		dismissible?: boolean;
		type?: BannerType;
		enabled?: boolean;
		text?: string;
		resetDismissed?: boolean;
	};
	updated?: string;
}

// App preferences

export interface AppPreferences {
	logos: {
		logoIcon: string;
		logoIconError: string;
		logoIconWarning: string;
		logoDefault: string;
		logoChat: string;
		logoEnterprise: string;
		logoCommunity: string;
		darkLogoDefault: string;
		darkLogoChat: string;
		darkLogoEnterprise: string;
		darkLogoCommunity: string;
	};
	theme: {
		backgroundColor: string;
		onBackgroundColor: string;
		onPrimaryColor: string;
		onSuccessColor: string;
		onWarningColor: string;
		onErrorColor: string;
		surface1Color: string;
		surface2Color: string;
		surface3Color: string;
		secondaryColor: string;
		primaryColor: string;
		successColor: string;
		warningColor: string;
		errorColor: string;
		darkBackgroundColor: string;
		darkOnBackgroundColor: string;
		darkOnPrimaryColor: string;
		darkOnSuccessColor: string;
		darkOnWarningColor: string;
		darkOnErrorColor: string;
		darkSurface1Color: string;
		darkSurface2Color: string;
		darkSurface3Color: string;
		darkSecondaryColor: string;
		darkPrimaryColor: string;
		darkSuccessColor: string;
		darkWarningColor: string;
		darkErrorColor: string;
		fontFamily: string;
	};
}

// Audit logs

export type AuditLogEventType = 'mcp_call' | 'local_agent_tool_call';
export type AuditLogTimestampSource = 'server' | 'client_reported';
export type AuditLogActorType = 'user' | 'agent' | 'device' | 'credential' | 'unknown';
export type AuditLogTargetType =
	| 'mcp_server'
	| 'mcp_tool'
	| 'mcp_resource'
	| 'mcp_prompt'
	| 'local_tool';
export type AuditLogOutcomeStatus = 'success' | 'failure' | 'denied' | 'timeout' | 'unknown';

export type AuditLogAPIKeyFilterOption = {
	// agentID and agentDisplayName are set instead of userID for the key of an agent, and are those of
	// the agent's record even after it is deleted.
	agentID?: string;
	agentDisplayName?: string;
	maskedKey: string;
	name: string;
	revoked: boolean;
	userDisplayName: string;
	userID: string;
	value: string;
};

export type AuditLogFilterOption = string | AuditLogAPIKeyFilterOption;

export type AuditLogTargetRef = {
	targetType: AuditLogTargetType;
	id?: string;
	name?: string;
};

export type AuditLogPayloadDetails = {
	headers?: Record<string, string | string[]> | string;
	body?: unknown;
	mutatedBody?: unknown;
	originalBody?: unknown;
	mutated: boolean;
};

export type WebhookStatus = {
	type?: string;
	method?: string;
	url?: string;
	name?: string;
	tool?: string;
	status?: string;
	message: string;
};

export type AuditLogDetails = {
	trace?: {
		sessionID?: string;
		requestID?: string;
		idempotencyKey?: string;
		toolUseID?: string;
		turnID?: string;
	};
	network?: { clientIP?: string };
	client?: { name?: string; version?: string; userAgent?: string };
	agent?: {
		provider?: 'claude_code' | 'codex' | 'vscode' | 'cursor' | 'kiro' | string;
		version?: string;
		cliName?: string;
		cliVersion?: string;
		model?: string;
		modelID?: string;
		permissionMode?: string;
	};
	device?: {
		id?: string;
		deploymentID?: number;
		hostname?: string;
		os?: string;
		architecture?: string;
		localUsername?: string;
	};
	scope?: { powerUserWorkspaceID?: string; mcpServerCatalogEntryName?: string };
	environment?: {
		cwd?: string;
		gitRoot?: string;
		gitRemotes?: string[];
		gitBranch?: string;
		gitCommit?: string;
		reportedUserEmail?: string;
		transcriptPath?: string;
	};
	request?: AuditLogPayloadDetails;
	response?: AuditLogPayloadDetails;
	webhookStatuses?: WebhookStatus[];
	rawEvent?: unknown;
	startedAt?: string;
	payloadRedacted: boolean;
	// Payload bodies that are stored but could not be read back, e.g. "response.body".
	unavailablePayloads?: string[];
};

export interface AuditLogEvent {
	id: string | number;
	timestamp: {
		occurredAt: string;
		recordedAt: string;
		source: AuditLogTimestampSource;
	};
	eventType: AuditLogEventType;
	actor: {
		actorType: AuditLogActorType;
		id?: string;
		/** The agent's name when the actor is an agent, also after the agent is deleted. */
		displayName?: string;
		/** The user an agent acted for, when the actor is an agent that acted for one. The agent is still the actor. */
		onBehalfOf?: { kind: 'user' | 'agent'; id: string };
		/** Redacted authentication credential identifier when the actor is a known user or agent. */
		credentialID?: string;
		/** Current lifecycle state of the API key represented by credentialID, or by id for credential actors. */
		apiKeyRevoked?: boolean;
	};
	action: { operation: string; name?: string; kind?: string };
	target: AuditLogTargetRef & { parent?: AuditLogTargetRef };
	outcome: {
		status: AuditLogOutcomeStatus;
		httpStatus?: number;
		reason?: string;
		error?: string;
		durationMs?: number;
	};
	/**
	 * Source-independent short client label: the MCP client name or the local-agent provider.
	 * Present in list responses so the table can render the Client column without fetching details.
	 */
	client?: string;
	details?: AuditLogDetails;
}
export interface McpAuditLogToolCallStatItem {
	createdAt: string;
	userID: string;
	processingTimeMs: number;
	responseStatus: number;
	error: string;
}
export interface McpAuditLogToolCallStat {
	toolName: string;
	callCount: number;
	items?: McpAuditLogToolCallStatItem[];
}
export interface McpAuditLogResourceReadStat {
	resourceUri: string;
	readCount: number;
}
export interface McpAuditLogPromptReadStat {
	promptName: string;
	readCount: number;
}
export interface McpAuthLogUsageStatItem {
	mcpID: string;
	mcpServerInstanceName: string;
	mcpServerName: string;
	mcpServerDisplayName: string;
	toolCalls?: McpAuditLogToolCallStat[];
	resourceReads?: McpAuditLogResourceReadStat[];
	promptReads?: McpAuditLogPromptReadStat[];
}
export interface McpAuditLogUsageStats {
	items: McpAuthLogUsageStatItem[];
	timeStart: string;
	timeEnd: string;
	totalCalls: number;
	uniqueUsers: number;
}
export type AuditLogURLFilters = {
	api_key_id?: string | null;
	event_type?: string | null;

	// Unified, source-agnostic filters used by the audit log UI. These map to the correct
	// underlying column per source in the backend and can be combined across sources.
	actor?: string | null; // matches an Obot user id, "agent:<id>" for an agent, or an enrolled device id
	actor_kind?: string | null; // "user" or "agent"
	// With an actor that is a user, also lists the calls agents made on the user's behalf.
	include_on_behalf_of?: string | null;
	// Lists only the calls agents made on behalf of these users, which every other filter narrows.
	on_behalf_of?: string | null;
	operation?: string | null; // MCP call type; local-agent tool calls are implicitly tools/call
	mcp_server?: string | null; // MCP server (id/display name) or a local-agent row's MCP parent
	tool?: string | null; // MCP call identifier or local-agent action name
	outcome?: string | null; // normalized status: success/failure/denied/timeout/unknown
	client?: string | null; // MCP client name or local-agent provider
	// Duration is a client-side preset bucket ("minMs-maxMs"); the page translates it to the
	// processing_time_min/max params below before querying the backend.
	duration?: string | null;
	processing_time_min?: number | null; // duration filter, milliseconds
	processing_time_max?: number | null;

	// Legacy source-specific filters. Used for audit log exports.
	// MCP filters:
	user_id?: string | null;
	mcp_server_catalog_entry_name?: string | null;
	mcp_server_display_name?: string | null;
	mcp_id?: string | null;
	call_identifier?: string | null;
	client_name?: string | null;
	client_version?: string | null;
	client_ip?: string | null;
	call_type?: string | null; // tools/call, resources/read, prompts/get
	session_id?: string | null;
	// Local-agent tool-call filters
	agent_provider?: string | null;
	status?: string | null;
	tool_name?: string | null;
	tool_kind?: string | null;
	device_id?: string | null;

	start_time?: string | null; // RFC3339 format (e.g., "2024-01-01T00:00:00Z"
	end_time?: string | null;
	limit?: number | null;
	offset?: number | null;
	query?: string | null;
	response_status?: string | null;
};

export type AuditLogFilters = {
	userId?: string | null;
	mcpServerCatalogEntryName?: string | null;
	mcpServerDisplayName?: string | null;
	client?: string | null;
	callType?: string | null; // tools/call, resources/read, prompts/get
	sessionId?: string | null;
	startTime?: string | null; // RFC3339 format (e.g., "2024-01-01T00:00:00Z"
	endTime?: string | null;
	limit?: number | null;
	offset?: number | null;
	sortBy?: string | null; // Field to sort by (e.g., "created_at", "user_id", "call_type")
	sortOrder?: string | null; // Sort order: "asc" or "desc"
};
export type McpAuditLogUsageFilters = {
	mcp_id?: string;
	mcp_server_catalog_entry_names?: string;
	mcp_server_display_names?: string;
	user_ids?: string;
	// Counts only the calls agents made on behalf of these users.
	on_behalf_of?: string;
	start_time?: string | null;
	end_time?: string | null;
};
export type McpServerOrInstanceAuditLogStatsFilters = {
	start_time?: string;
	end_time?: string;
};
export type UsageStatsFilters = {
	mcp_id?: string;
	user_ids?: string;
	// Counts only the calls agents made on behalf of these users.
	on_behalf_of?: string;
	mcp_server_display_names?: string;
	mcp_server_catalog_entry_names?: string;
	start_time?: string | null;
	end_time?: string | null;
};

// Bootstrap

export interface BootstrapStatus {
	enabled: boolean;
	setupEnabled: boolean;
}

// Claude
export type ClaudeConfig = {
	enabled: boolean;
	environments?: ClaudeEnvironment[];
	mappings?: ClaudeOrganizationAccount[];
	defaultWorkerImage?: string;
	defaultRunnerImage?: string;
};
export type ClaudeEnvironment = {
	mcpServerIDs?: string[] | null;
	egressSecrets?: EgressSecret[];
	id: string;
	displayName: string;
	organizationID: string;
	environmentID: string;
	profiles: EnvironmentProfile[];
	runtime: ClaudeRuntime;
	claudeTagUserID?: string;
	claudeTagEnabled: boolean;
};
export type ClaudeEnvironmentPayload = Omit<
	ClaudeEnvironment,
	'environmentID' | 'organizationID'
> & {
	environmentID?: string;
	environmentKey?: string;
	organizationID?: string;
};
export type ClaudeOrganizationAccount = {
	organizationID: string;
	account: string;
	uuid: string;
	displayName: string;
	email: string;
	userID: string;
};
export type ClaudeResources = {
	actorCPU?: string;
	actorMemory?: string;
	idleTimeoutMinutes?: number;
	sessionRetentionDays?: number;
};
export type ClaudeRuntime = {
	managedSettings?: Record<string, unknown>;
	image: string;
	workerImage: string;
	allowAllEgress?: boolean;
	llmProxy?: boolean;
	egressHosts: string[];
	worker: {
		workerReplicas: number;
		cpuLimit: string;
		memoryLimit: string;
	};
	resources: ClaudeResources;
};
export type ClaudeSession = {
	metadata: {
		deletionTimestamp?: string;
		name: string;
	};
	spec: {
		claudeAccount: string;
		claudeDone?: boolean;
		claudeEnvironment: string;
		claudeFinishedAt?: string;
		claudeRepositories?: { revision?: string; url: string }[] | null;
		claudeSession: string;
		displayName: string;
		slackChannelName?: string;
		slackLink?: string;
		slackSenderHandle?: string;
		slackSenderName?: string;
		suspended?: boolean;
		userID: string;
	};
	status: {
		error?: string;
		state?: string;
	};
};
export type EgressSecret = {
	id: string;
	hostname: string;
	header: string;
	value?: string;
};
export type EnvironmentProfile = {
	allowClaudeMCP?: boolean;
	egressSecrets?: EgressSecret[];
	name: string;
	subjects: AccessControlRuleSubject[];
	mcpServerIDs: string[] | null;
	egressHosts?: string[];
	allowAllEgress?: boolean;
	resources: ClaudeResources;
};

// Device code

export interface DeviceCodeVerificationResponse {
	authorized: boolean;
}

// Device scans

// Device scans — payload shape matches apiclient/types/devicescan.go.
export interface DeviceScan {
	id: number;
	receivedAt: string;
	submittedBy?: string;
	scannerVersion: string;
	scannedAt: string;
	deviceID: string;
	hostname: string;
	os: string;
	arch: string;
	username?: string;
	files: DeviceScanFile[];
	mcpServers: DeviceScanMCPServer[];
	skills: DeviceScanSkill[];
	plugins: DeviceScanPlugin[];
	clients: DeviceScanClient[];
}
export interface DeviceScanClient {
	name: string;
	version?: string;
	binaryPath?: string;
	installPath?: string;
	configPath?: string;
	hasMCPServers: boolean;
	hasSkills: boolean;
	hasPlugins: boolean;
}
export interface DeviceScanFile {
	path: string;
	sizeBytes: number;
	oversized: boolean;
	content?: string;
}
export interface DeviceScanList {
	items: DeviceScan[] | null;
}
export type DeviceScanListFilters = {
	limit?: number;
	offset?: number;
	submittedBy?: string[];
	deviceId?: string[];
	groupByDevice?: boolean;
};
export interface DeviceScanMCPServer {
	id: number;
	client: string;
	projectPath?: string;
	file?: string;
	configHash?: string;
	envKeys: string[];
	headerKeys: string[];
	name: string;
	transport: string;
	command?: string;
	args?: string[];
	url?: string;
}
export interface DeviceScanPlugin {
	id: number;
	client: string;
	projectPath?: string;
	configPath?: string;
	name: string;
	pluginType: string;
	version?: string;
	description?: string;
	author?: string;
	marketplace?: string;
	files: string[];
	enabled: boolean;
	hasMCPServers: boolean;
	hasSkills: boolean;
	hasRules: boolean;
	hasCommands: boolean;
	hasHooks: boolean;
}
export interface DeviceScanResponse extends DeviceScanList {
	total: number;
	limit: number;
	offset: number;
}
export interface DeviceScanSkill {
	id: number;
	client: string;
	projectPath?: string;
	file?: string;
	name: string;
	description?: string;
	files: string[];
	hasScripts: boolean;
	gitRemoteURL?: string;
}

// Files

export interface Files {
	items: File[];
}
export interface File {
	name: string;
}

// Images

export interface ImageResponse {
	imageUrl: string;
}

// K8s server

export interface K8sServerEvent {
	action: string;
	count: number;
	eventType: string;
	message: string;
	reason: string;
	time: string;
}
export interface K8sServerDetail {
	deploymentName: string;
	events: K8sServerEvent[];
	isAvailable: boolean;
	lastRestart: string;
	namespace: string;
	readyReplicas: number;
	replicas: number;
}
export interface K8sServerLog {
	message: string;
}

// Licensing
export interface LicenseEntitlementViolation {
	type: string;
	namespace?: string;
	name?: string;
	message?: string;
}

// MCP catalog servers

export interface MCPCatalogServer {
	id: string;
	alias?: string;
	userID: string;
	configured: boolean;
	catalogEntryID: string;
	missingRequiredEnvVars: string[];
	missingRequiredHeader?: string[];
	missingOAuthCredentials?: boolean;
	mcpCatalogID: string;
	created: string;
	deleted?: string;
	updated: string;
	type: string;
	mcpServerInstanceUserCount?: number;
	manifest: MCPServer;
	oauthMetadata?: OAuthMetadata;
	serverUserType: 'singleUser' | 'multiUser';
	needsK8sUpdate?: boolean;
	needsURL?: boolean;
	toolPreviewsLastGenerated?: string;
	lastUpdated?: string;
	powerUserWorkspaceID?: string;
	deploymentStatus?: string;
	// Retained while legacy composite child deployments can still be migrated.
	compositeName?: string;
	vmcpID?: string;
	vmcpComponentID?: string;
	vmcpInstanceID?: string;
	template?: boolean;
	canConnect?: boolean;
}
export interface OAuthMetadata {
	protectedResourceUrl?: string;
	authorizationServerUrl?: string;
	protectedResourceMetadata?: Record<string, unknown>;
	authorizationServerMetadata?: Record<string, unknown>;
	clientRegistration?: Record<string, unknown>;
	dynamicClientRegistration?: boolean;
	clientIdMetadataDocumentSupported?: boolean;
}
export interface MCPServerInstance {
	id: string;
	created: string;
	deleted?: string;
	links?: Record<string, string>;
	metadata?: Record<string, string>;
	config?: MCPConfig[];
	configured: boolean;
	missingRequiredHeaders?: string[];
	userID: string;
	mcpServerID?: string;
	mcpCatalogID?: string;
}

// Virtual MCPs

export type VMCPConfigurationPolicyType = 'prohibited' | 'fixed' | 'userAllowed';

export interface VMCPConfigurationPolicy {
	key: string;
	policy?: VMCPConfigurationPolicyType;
	value?: string;
	secretBinding?: MCPSecretBinding;
}

export interface VMCPComponentCatalogEntrySnapshot {
	manifest: MCPCatalogEntryServerManifest;
	unsupportedTools?: string[];
}

export interface VMCPComponent {
	catalogEntry: VMCPComponentCatalogEntrySnapshot;
	configuration?: VMCPConfigurationPolicy[];
	forceSingleUser?: boolean;
	id?: string;
	mcpCatalogID: string;
	mcpServerCatalogEntryID: string;
	name: string;
	oauthCredentialID?: string;
	sourceDigest?: string;
	toolOverrides?: ToolOverride[];
	toolPrefix?: string;
}

export interface VMCPProfile {
	// Server-assigned and immutable. Send it back to keep the profile; omit it only for a new profile.
	id?: string;
	name: string;
	subjects: AccessControlRuleSubject[];
	vmcpPermissions?: VMCPProfilePermissions;
}

export interface VMCPProfilePermissions {
	allowAllComponents?: boolean;
	allowedComponents?: Record<string, VMCPComponentSet>;
}

export interface VMCPComponentSet {
	// Null or omitted means all tools; an empty array grants no tools.
	allowedTools?: string[] | null;
}

export interface VMCPManifest {
	components: VMCPComponent[];
	description?: string;
	displayName: string;
	icon?: string;
	profiles?: VMCPProfile[];
	toolSearch?: boolean;
}

export interface VMCPStatus {
	components?: VMCPComponentStatus[];
	ready?: boolean;
	// A catalog-synced vMCP refuses every connection while a catalog entry it uses is missing.
	sourceMissing?: boolean;
}

// The OAuth an administrator preconfigured for one remote component of a shared vMCP
// (apiclient/types/vmcp.go). Everyone who reaches the component through the vMCP, users and agents
// alike, connects upstream as the one account it was authorized with, and users are not asked to
// authorize the component themselves while it is set. It describes the grant, never its tokens.
export const VMCPPreconfiguredOAuthStates = {
	/**
	 * No grant, and the component is not known to need OAuth. Obot's background probe may not have
	 * found that it does yet, so it can still be authorized.
	 */
	NotRequired: 'not_required',
	/** No grant, and the component is known to need OAuth. */
	NeedsAuthorization: 'needs_authorization',
	Authorized: 'authorized',
	/** The provider refused to refresh the grant, or the upstream URL changed: authorize it again. */
	Invalid: 'invalid'
} as const;

export type VMCPPreconfiguredOAuthState =
	(typeof VMCPPreconfiguredOAuthStates)[keyof typeof VMCPPreconfiguredOAuthStates];

export interface VMCPPreconfiguredOAuth {
	vmcpID: string;
	componentID: string;
	state: VMCPPreconfiguredOAuthState;
	/** The user ID of the administrator who authorized the grant. */
	authorizedBy?: string;
	authorizedAt?: string;
	/** The upstream URL, only when the catalog entry fixes it. */
	target?: string;
	/** Only the hostname of a URL that comes from the vMCP's fixed configuration. It is not a URL. */
	targetHostname?: string;
	scopes?: string[];
	invalidReason?: string;
}

export interface VMCPPreconfiguredOAuthAuthorization {
	authURL: string;
	/** authURL is Obot's local login URL, to run with `obot mcp login` on the administrator's own machine. */
	localhostCallback?: boolean;
}

export interface VMCPComponentStatus {
	/** An outdated snapshot that migrated connections retain while the component itself is current. */
	connectionSnapshot?: VMCPComponentCatalogEntrySnapshot;
	error?: string;
	name: string;
	ready?: boolean;
	needsUpdate?: boolean;
	sourceMissing?: boolean;
	/** Why the tunnel assigned to the component's Git-synced entry cannot be adopted; the component keeps its snapshot. */
	tunnelAssignmentError?: string;
	/**
	 * The MCP tunnel updating the component would deploy, empty for a direct connection. The catalog entry
	 * does not include a tunnel assigned to a Git-synced entry, so the diff uses this instead.
	 */
	updateTunnelName?: string;
}

export interface VMCP extends VMCPManifest {
	localhostCallbackPaths?: string[];
	/** IDs of components whose URL the requesting user's connection supplies. */
	connectionURLComponents?: string[];
	created: string;
	creatorUserID?: string;
	deleted?: string;
	id: string;
	links?: Record<string, string>;
	metadata?: Record<string, string>;
	sourceURL?: string;
	staticConfigurationHash?: string;
	status?: VMCPStatus;
	type?: string;
	userID?: string;
}

export interface VMCPList {
	items: VMCP[];
}

export interface VMCPConfiguration {
	components: Record<string, Record<string, string>>;
}

export interface VMCPConfigurationPresence {
	configuredFields: string[];
}

export interface VMCPInstanceManifest {
	// Null or omitted follows the current grant; an empty map selects no tools.
	componentSet?: Record<string, VMCPComponentSet> | null;
	vmcpID: string;
}

export interface VMCPInstanceStatus {
	configured?: boolean;
	missingRequiredConfiguration?: string[];
	userConfigurationHash?: string;
	/** Present once the controller has written configuration status. */
	configurationCheckHash?: string;
}

export interface VMCPInstance extends VMCPInstanceManifest {
	created: string;
	deleted?: string;
	id: string;
	links?: Record<string, string>;
	metadata?: Record<string, string>;
	status?: VMCPInstanceStatus;
	type?: string;
	userID: string;
}

export interface VMCPInstanceList {
	items: VMCPInstance[];
}

// MCP runtime

export type Runtime = 'npx' | 'uvx' | 'containerized' | 'remote' | 'vmcp' | 'openapi' | 'builtin';

export interface OpenAPISource {
	url?: string;
	content?: string;
}
export interface OpenAPIRuntimeConfig {
	source: OpenAPISource;
	baseURL?: string;
	egressDomains?: string[];
	denyAllEgress?: boolean;
}
export interface MCPConfigurationOption {
	name: string;
	value: string;
	description?: string;
}
export interface MCPSubField {
	description: string;
	file?: boolean;
	dynamicFile?: boolean;
	interpolated?: boolean;
	key: string;
	name: string;
	options?: MCPConfigurationOption[];
	required: boolean;
	sensitive: boolean;
	value?: string;
	/** The value is stored by Obot and omitted from the manifest. */
	static?: boolean;
	prefix?: string;
	secretBinding?: MCPSecretBinding;
}
export interface MCPSecretBinding {
	name: string;
	key: string;
}
export interface MCPAllowedSecretBindingTarget {
	name: string;
	keys: string[];
}
export interface UVXRuntimeConfig {
	package: string;
	command?: string;
	args?: string[];
	egressDomains?: string[];
	denyAllEgress?: boolean;
	startupTimeoutSeconds?: number;
}
export interface NPXRuntimeConfig {
	package: string;
	args?: string[];
	egressDomains?: string[];
	denyAllEgress?: boolean;
	startupTimeoutSeconds?: number;
}
export interface ContainerizedRuntimeConfig {
	image: string;
	port: number;
	path: string;
	healthzPath?: string;
	command?: string;
	args?: string[];
	egressDomains?: string[];
	denyAllEgress?: boolean;
	startupTimeoutSeconds?: number;
}
export interface MCPResourceRequests {
	cpu?: string;
	memory?: string;
}
export interface MCPResourceRequirements {
	requests?: MCPResourceRequests;
	limits?: MCPResourceRequests;
}
export interface RemoteRuntimeConfig {
	localhostCallbackEnabled?: boolean;
	localhostCallbackPath?: string;
	fixedURL?: string;
	hostname?: string;
	isTemplate?: boolean;
	tunnelName?: string;
	url: string;
	urlTemplate?: string;
}
export interface RemoteCatalogConfig {
	localhostCallbackEnabled?: boolean;
	localhostCallbackPath?: string;
	fixedURL?: string;
	hostname?: string;
	tunnelName?: string;
	tunnelRequired?: boolean;
	urlTemplate?: string;
}
export type ResourceRuntimeConfig = MCPResourceRequirements;
export interface MultiUserConfig {
	userDefinedHeaders?: MCPSubField[];
}
export interface ToolOverride {
	name: string;
	/**
	 * Snapshot of the original tool description at the time the override was created.
	 * Used for display purposes only; the live description from the MCP server is
	 * still the source of truth unless an overrideDescription is provided.
	 */
	description?: string;
	/** Name exposed by the virtual MCP. */
	overrideName?: string;
	/**
	 * Optional description override. When empty or undefined, the live description
	 * from the MCP server should be used.
	 */
	overrideDescription?: string;
	/**
	 * Whether this tool is included in the virtual MCP's allowlist.
	 */
	enabled?: boolean;
	/**
	 * Client-only. Set when a refresh finds this tool is no longer returned by the server.
	 * Do not persist this field.
	 */
	removed?: boolean;
}

// MCP servers

export interface MCPServer {
	description?: string;
	shortDescription?: string;
	icon?: string;
	injectObotHeaders?: ObotHeader[];
	name?: string;
	config?: MCPConfig[];
	toolPreview?: MCPServerTool[];
	metadata?: {
		categories?: string;
		deprecated?: string;
	};

	runtime: Runtime;
	uvxConfig?: UVXRuntimeConfig;
	npxConfig?: NPXRuntimeConfig;
	containerizedConfig?: ContainerizedRuntimeConfig;
	openAPIConfig?: OpenAPIRuntimeConfig;
	remoteConfig?: RemoteRuntimeConfig;
	resources?: MCPResourceRequirements;
}
export interface MCPServerTool {
	id: string;
	name: string;
	description?: string;
	metadata?: Record<string, string>;
	params?: Record<string, string>;
	credentials?: string[];
	enabled?: boolean;
	unsupported?: boolean;
}
export interface MCPServerPrompt {
	name: string;
	description: string;
	arguments?: {
		description: string;
		name: string;
		required: boolean;
	}[];
}
export interface McpServerResource {
	uri: string;
	name: string;
	mimeType: string;
}
export interface MCPInfo extends MCPServer {
	metadata?: {
		'allow-multiple'?: string;
		categories?: string;
	};
	repoURL?: string;
}
export interface MCP {
	id: string;
	created: string;
	manifest: MCPInfo;
	type: string;
}

// Models

export interface ModelProvider {
	id: string;
	name: string;
	description?: string;
	icon?: string;
	iconDark?: string;
	configured: boolean;
	modelsBackPopulated?: boolean;
	requiredConfigurationParameters?: {
		name: string;
		friendlyName?: string;
		description?: string;
		sensitive?: boolean;
		hidden?: boolean;
	}[];
	entitlementsMissing?: boolean;
	missingConfigurationParameters?: string[];
	created: string;
	optionalConfigurationParameters?: {
		name: string;
		friendlyName?: string;
		description?: string;
		sensitive?: boolean;
		hidden?: boolean;
	}[];
	image: string;
	port: number;
	path?: string;
	dialect?: string;
	type: 'modelprovider';
}
export interface Model {
	id: string;
	active: boolean;
	alias?: string;
	aliasAssigned: boolean;
	created: number;
	modelProvider: string;
	modelProviderName: string;
	name: string;
	displayName: string;
	targetModel: string;
	dialect?: string;
	usage: string;
	icon?: string;
	iconDark?: string;
}
export const ModelAlias = {
	Llm: 'llm',
	LlmMini: 'llm-mini'
} as const;
export type ModelAlias = (typeof ModelAlias)[keyof typeof ModelAlias];
export interface DefaultModelAlias {
	alias: ModelAlias;
	model: string;
}

// Organization

export interface OrgUser {
	internal?: boolean;
	created: string;
	username: string;
	email: string;
	role: number;
	effectiveRole: number;
	groups: string[];
	authProviderGroups?: string[];
	iconURL: string;
	id: string;
	lastActiveDay?: string;
	displayName?: string;
	deletedAt?: string;
	originalEmail?: string;
	originalUsername?: string;
	/** Lifecycle status. A disabled user keeps their account and data but cannot sign in or use credentials. */
	status?: OrgUserStatus;
	disabledAt?: string;
	disabledReason?: OrgUserDisabledReason;
	/** What controls the user's status: Obot, or an identity provider through SCIM. */
	managementSource?: OrgUserManagementSource;
	/** Set in user lists only for a support recovery user, to `RECOVERY_AUTH_PROVIDER`. */
	currentAuthProvider?: string;
}
export type OrgUserStatus = 'active' | 'disabled' | 'deleted';
export type OrgUserDisabledReason = 'scim_inactive' | 'scim_unprovisioned' | 'scim_deleted';
export type OrgUserManagementSource = 'obot' | 'scim';
export interface OrgGroup {
	id: string;
	name: string;
	iconURL?: string;
}

/**
 * Where a group listing came from. `cache` is Obot's own record of groups, which holds the ones seen
 * during previous sign-ins plus any resolved by ID for a policy, and is therefore partial.
 */
export type OrgGroupSource = 'provider' | 'cache';

export interface OrgGroupPage {
	items: OrgGroup[];
	nextCursor?: string;
	source: OrgGroupSource;
	/** True when the auth provider could not be listed and this fell back to cached groups. */
	degraded: boolean;
	/**
	 * True when the cursor that was sent could not be honored, so these items are the first page of
	 * a fresh listing rather than the page that was asked for.
	 */
	reset: boolean;
}

// Profile

export interface Profile {
	id: string;
	email: string;
	iconURL: string;
	role: number;
	effectiveRole: number;
	groups: string[];
	authProviderGroups?: string[];
	loaded?: boolean;
	hasAdminAccess?: () => boolean;
	isAdmin?: () => boolean;
	isAdminReadonly?: () => boolean;
	isOwner?: () => boolean;
	isBootstrapUser?: () => boolean;
	/** A support recovery session, which may only use the auth providers view. */
	isRecoveryUser?: () => boolean;
	unauthorized?: boolean;
	/** The server refused the session because the account is not active. */
	accountInactive?: boolean;
	environmentRestricted?: boolean;
	username: string;
	currentAuthProvider?: string;
	expired?: boolean;
	created?: string;
	displayName?: string;
	requirePasswordChange?: boolean;
}

// Schedule

export interface Schedule {
	interval: string;
	hour: number;
	minute: number;
	day: number;
	weekday: number;
	timezone: string;
}

// Sites

export interface Sites {
	sites?: Site[];
	siteTool?: string;
}
export interface Site {
	site?: string;
	description?: string;
}

// Tool references

export interface ToolReference {
	id: string;
	name: string;
	description?: string;
	active: boolean;
	builtin: boolean;
	bundle?: boolean;
	bundleToolName?: string;
	created: string;
	credentials: string[];
	reference: string;
	resolved: boolean;
	revision: string;
	toolType: string;
	type: string;
	metadata?: {
		icon?: string;
		oauth?: string;
		category?: string;
	};
}
export interface ToolReferenceList {
	readonly?: boolean;
	items: ToolReference[];
}

// Version

export interface Version {
	hasModelProvider?: boolean | null;
	hasValidLicense?: boolean;
	mcpTesterModelProxyAvailable?: boolean;
	latestVersion?: string;
	sessionStore?: string;
	obot?: string;
	authEnabled?: boolean;
	enterprise?: boolean;
	community?: boolean;
	cloud?: boolean;
	userCount?: number;
	userLimit?: number;
	deviceCount?: number;
	deviceLimit?: number;
	licenseEntitlementViolations?: LicenseEntitlementViolation[];
	billingEnabled?: boolean;
	/** Support recovery keys are configured, so recovery links work and the recovery routes exist. */
	recoveryEnabled?: boolean;
	upgradeAvailable?: boolean;
	engine?: 'docker' | 'kubernetes' | 'local';
	mcpNetworkPolicyEnabled?: boolean;
	mcpDefaultDenyAllEgress?: boolean;
	claudeEnvironmentsEnabled?: boolean;
	hideK8sDetails?: boolean;
	disableLegacyChat?: boolean;
}

// Workspaces

export type Workspace = {
	id: string;
	userID: string;
	created: string;
	role: number;
	type: string;
};
export type LaunchType = 'hosted' | 'remote' | 'openapi';
export type LaunchServerType = LaunchType | 'multi';

export interface SkillStats {
	skills: number;
	sources: number;
	invalid: number;
}

export interface Skill {
	id: string;
	created?: string;
	deleted?: string | null;
	type: string;
	name?: string;
	description?: string;
	displayName?: string;
	license?: string;
	compatibility?: string;
	allowedTools?: string;
	metadata?: Record<string, unknown>;
	repoID?: string;
	repoURL?: string;
	repoRef?: string;
	commitSHA?: string;
	relativePath?: string;
	installHash?: string;
	valid?: boolean;
	validationError?: string;
	lastIndexedAt?: string;
}
