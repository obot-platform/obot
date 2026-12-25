import { DEFAULT_MCP_CATALOG_ID } from '$lib/constants';
import { HttpError } from '$lib/errors';
import { buildQueryString } from '$lib/url';
import {
	doDelete,
	doGet,
	doGetForResponse,
	doPatch,
	doPost,
	doPut,
	type Fetcher,
	type PaginatedResponse
} from '../http';
import { AUDIT_LOG_FILTER_OPTIONS_LIMIT } from '../user/constants';
import type {
	AuditLogFilterOption,
	ModelProvider,
	MCPCatalogServer,
	MCPServerInstance,
	MCPServerTool,
	Model,
	ModelAlias,
	DefaultModelAlias,
	BootstrapStatus,
	AppPreferences,
	AppNotification,
	AccessControlRule,
	AccessControlRuleManifest,
	K8sServerDetail,
	MCPAllowedSecretBindingTarget,
	MCPSubField,
	OAuthMetadata,
	Skill,
	VMCPInstance
} from '../user/types';
import type {
	CatalogEntryTunnelAssignment,
	MCPCatalog,
	MCPCatalogEntry,
	MCPCatalogEntryServerManifest,
	MCPCatalogManifest,
	MCPCatalogServerManifest,
	ModelAccessPolicy,
	ModelAccessPolicyManifest,
	RegistrySettings,
	ModelProxySettings,
	ModelProxySettingsUpdateManifest,
	ModelProxyUsage,
	AuthProvider,
	ResidualGroupData,
	SCIMConnection,
	SCIMConnectionReview,
	SCIMEnablePreview,
	SCIMEnableResult,
	SCIMEnforceResult,
	SCIMGroupDeletionResult,
	SCIMGroupList,
	SCIMPage,
	SCIMRequestFailure,
	SCIMSetupGroup,
	SCIMSetupUser,
	MCPFilter,
	MCPFilterManifest,
	MCPGuardrail,
	MCPGuardrailProvider,
	TempUser,
	ScheduledAuditLogExport,
	StorageCredentials,
	AuditLogExport,
	AuditLogExportInput,
	AuditLogType,
	ScheduledAuditLogExportInput,
	K8sSettings,
	ServerK8sSettings,
	ImagePullSecret,
	ImagePullSecretCapability,
	ImagePullSecretManifest,
	ImagePullSecretRefreshResponse,
	ImagePullSecretTestRequest,
	ImagePullSecretTestResponse,
	GitCredential,
	GitCredentialManifest,
	MCPTunnel,
	MCPTunnelManifest,
	TunnelConnection,
	GroupRoleAssignment,
	GroupRoleAssignmentList,
	MCPCapacityInfo,
	MCPServerOAuthCredentialRequest,
	MCPServerOAuthCredentialStatus,
	TokenUsageStats,
	TokenUsageStatsFilters,
	TokenUsageTimeRange,
	TotalTokenUsage,
	TokenUsage,
	SkillRepository,
	SkillRepositoryManifest,
	SkillAccessPolicy,
	SkillAccessPolicyManifest,
	SystemMCPCatalog,
	SystemMCPCatalogManifest,
	SystemMCPServer,
	SystemMCPServerCatalogEntry,
	SystemMCPServerCatalogEntryManifest,
	SystemMCPServerManifest,
	DeviceMCPServerOccurrenceResponse,
	DeviceMCPServerDetail,
	DeviceScanStats,
	DeviceSkillListFilters,
	DeviceSkillOccurrenceResponse,
	DeviceSkillDetail,
	DeviceSkillStatResponse,
	DeviceClientFleetSummary,
	DeviceClientFleetSummaryResponse,
	DeviceClientListFilters,
	OAuthDebuggerAuthorizationURL,
	OAuthDebuggerAuthorizationURLRequest,
	OAuthDebuggerEntryConfig,
	OAuthDebuggerRegisterClientResponse,
	OAuthDebuggerTokenRequest,
	OAuthToken,
	AppPreferencesManifest,
	AppNotificationManifest,
	BillingSession,
	License,
	LicenseManifest,
	CommunityLicenseEnrollment,
	LLMAuditLog,
	LLMAuditLogURLFilters,
	EgressAuditLog,
	EgressAuditLogURLFilters,
	EnforcementDecisionAllowlistCheck,
	EnforcementDecisionEvent,
	EnforcementDecisionURLFilters,
	MDMAsset,
	MDMAssetList,
	MDMAssetSource,
	MDMConfiguration,
	MDMConfigurationEnforcementInput,
	MDMConfigurationInput,
	MDMDevice,
	MDMEnrollmentKey,
	MDMEnrollmentKeyCreateResponse,
	LocalAuthUser,
	ProductTelemetryConsent,
	RecoveryNotice
} from './types';

type ItemsResponse<T> = { items: T[] | null };
type RequestOptions = { fetch?: Fetcher; dontLogErrors?: boolean; signal?: AbortSignal };

export async function listMCPSecretBindingTargets(
	opts?: RequestOptions
): Promise<MCPAllowedSecretBindingTarget[]> {
	const response = (await doGet(
		'/mcp-server-binding-secrets',
		opts
	)) as ItemsResponse<MCPAllowedSecretBindingTarget>;
	return response.items ?? [];
}

// Access control rules

export async function listAccessControlRules(opts?: {
	fetch?: Fetcher;
	signal?: AbortSignal;
}): Promise<AccessControlRule[]> {
	const response = (await doGet(
		`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/access-control-rules`,
		opts
	)) as ItemsResponse<AccessControlRule>;
	return response.items ?? [];
}

export async function getAccessControlRule(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<AccessControlRule> {
	const response = (await doGet(
		`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/access-control-rules/${id}`,
		opts
	)) as AccessControlRule;
	return response;
}

export async function createAccessControlRule(
	rule: AccessControlRuleManifest
): Promise<AccessControlRule> {
	const response = (await doPost(
		`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/access-control-rules`,
		rule
	)) as AccessControlRule;
	return response;
}

export async function updateAccessControlRule(
	id: string,
	rule: AccessControlRuleManifest
): Promise<AccessControlRule> {
	return (await doPut(
		`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/access-control-rules/${id}`,
		rule
	)) as AccessControlRule;
}

export async function deleteAccessControlRule(id: string): Promise<void> {
	await doDelete(`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/access-control-rules/${id}`);
}

// App preferences

export async function updateAppPreferences(
	preferences: AppPreferencesManifest,
	opts?: { fetch?: Fetcher }
) {
	return (await doPut('/app-preferences', preferences, opts)) as AppPreferences;
}

// App notification

export async function updateAppNotification(
	notification: AppNotificationManifest,
	opts?: { fetch?: Fetcher }
) {
	return (await doPut('/app-notification', notification, opts)) as AppNotification;
}

// Audit log exports

export async function getAuditLogExports(type: AuditLogType = 'mcp', opts?: { fetch?: Fetcher }) {
	const response = (await doGet(
		`/audit-log-exports?type=${type}`,
		opts
	)) as PaginatedResponse<AuditLogExport>;
	return response;
}

export async function getAuditLogExport(name: string, opts?: { fetch?: Fetcher }) {
	const response = (await doGet(`/audit-log-exports/${name}`, opts)) as AuditLogExport;
	return response;
}

export async function createAuditLogExport(
	request: AuditLogExportInput,
	opts?: { fetch?: Fetcher }
) {
	const response = (await doPost('/audit-log-exports', request, opts)) as AuditLogExport;
	return response;
}

export async function deleteAuditLogExport(name: string, opts?: { signal?: AbortSignal }) {
	await doDelete(`/audit-log-exports/${name}`, { signal: opts?.signal });
}

export async function getScheduledAuditLogExports(
	type: AuditLogType = 'mcp',
	opts?: { fetch?: Fetcher }
) {
	const response = (await doGet(
		`/scheduled-audit-log-exports?type=${type}`,
		opts
	)) as PaginatedResponse<ScheduledAuditLogExport>;
	return response;
}

export async function getScheduledAuditLogExport(
	name: string,
	opts?: { fetch?: Fetcher }
): Promise<ScheduledAuditLogExport> {
	const response = await doGet(`/scheduled-audit-log-exports/${name}`, opts);
	return response as ScheduledAuditLogExport;
}

export async function createScheduledAuditLogExport(
	request: ScheduledAuditLogExportInput,
	opts?: { dontLogErrors?: boolean }
) {
	const response = (await doPost(
		'/scheduled-audit-log-exports',
		request,
		opts
	)) as ScheduledAuditLogExport;
	return response;
}

export async function updateScheduledAuditLogExport(
	id: string,
	request: Partial<ScheduledAuditLogExportInput>,
	opts?: { dontLogErrors?: boolean }
) {
	const response = (await doPatch(
		`/scheduled-audit-log-exports/${id}`,
		request,
		opts
	)) as ScheduledAuditLogExport;
	return response;
}

export async function deleteScheduledAuditLogExport(name: string, opts?: { signal?: AbortSignal }) {
	await doDelete(`/scheduled-audit-log-exports/${name}`, { signal: opts?.signal });
}

// LLM audit logs

export async function getLLMAuditLog(id: string, opts?: { fetch?: Fetcher; signal?: AbortSignal }) {
	const response = (await doGet(`/llm-audit-logs/detail/${id}`, opts)) as LLMAuditLog;
	return response;
}

export async function listLLMAuditLogs(
	filters?: LLMAuditLogURLFilters,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
) {
	const queryString = buildQueryString(filters ?? {});
	const response = (await doGet(
		`/llm-audit-logs${queryString ? `?${queryString}` : ''}`,
		opts
	)) as PaginatedResponse<LLMAuditLog>;
	return response;
}

export async function listLLMAuditLogFilterOptions(
	filter: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal } & Partial<LLMAuditLogURLFilters>
) {
	const { fetch: fetchFn, signal, ...filters } = opts ?? {};
	const queryString = buildQueryString({ ...filters, limit: AUDIT_LOG_FILTER_OPTIONS_LIMIT });
	const response = (await doGet(
		`/llm-audit-logs/filter-options/${filter}${queryString ? `?${queryString}` : ''}`,
		{ fetch: fetchFn, signal }
	)) as { options: AuditLogFilterOption[] };
	return response;
}

// Egress audit logs

export async function listEgressAuditLogs(
	filters?: EgressAuditLogURLFilters,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
) {
	const queryString = buildQueryString(filters ?? {});
	return (await doGet(`/egress-audit-logs${queryString ? `?${queryString}` : ''}`, opts)) as {
		items: EgressAuditLog[] | null;
		total: number;
	};
}

export async function getEgressAuditLog(id: string, opts?: { fetch?: Fetcher }) {
	return (await doGet(`/egress-audit-logs/${encodeURIComponent(id)}`, opts)) as EgressAuditLog;
}

export async function listEgressAuditLogEnvironments(opts?: { fetch?: Fetcher }) {
	return (await doGet('/egress-audit-logs/environments', opts)) as Record<string, string>;
}

// Auth providers

export async function listAuthProviders(opts?: { fetch?: Fetcher }): Promise<AuthProvider[]> {
	const list = (await doGet('/auth-providers', opts)) as ItemsResponse<AuthProvider>;
	return list.items ?? [];
}

export async function configureAuthProvider(
	authProviderID: string,
	envs: Record<string, string>,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<void> {
	await doPost(`/auth-providers/${authProviderID}/configure`, envs, opts);
}

export async function getAuthProviderConfiguration(
	authProviderID: string
): Promise<Record<string, string>> {
	return (await doGet(`/auth-providers/${encodeURIComponent(authProviderID)}/configuration`, {
		dontLogErrors: true
	})) as Record<string, string>;
}

export async function revealAuthProvider(
	authProviderID: string,
	opts?: { fetch?: Fetcher }
): Promise<Record<string, string> | undefined> {
	const response = (await doPost(
		`/auth-providers/${authProviderID}/reveal`,
		{},
		{
			...opts,
			dontLogErrors: true
		}
	)) as Record<string, string> | undefined;
	return response;
}

export async function deconfigureAuthProvider(
	authProviderID: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/auth-providers/${authProviderID}/deconfigure`, {}, opts);
}

export async function stageAuthProvider(
	authProviderID: string,
	envs: Record<string, string>,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<void> {
	await doPost(`/auth-providers/${authProviderID}/stage`, envs, opts);
}

export async function unstageAuthProvider(
	authProviderID: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doDelete(`/auth-providers/${authProviderID}/stage`, opts);
}

// Returns the URL that starts the one-time login used to prove the staged provider works.
export async function verifyAuthProvider(
	authProviderID: string,
	opts?: { fetch?: Fetcher }
): Promise<string> {
	const response = (await doPost(`/auth-providers/${authProviderID}/verify`, {}, opts)) as {
		redirectURL: string;
	};
	return response.redirectURL;
}

export async function activateAuthProvider(
	authProviderID: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/auth-providers/${authProviderID}/activate`, {}, opts);
}

export async function getResidualGroupData(
	authProviderID: string,
	opts?: { fetch?: Fetcher }
): Promise<ResidualGroupData> {
	return (await doGet(`/auth-providers/${authProviderID}/residual-group-data`, {
		...opts,
		dontLogErrors: true
	})) as ResidualGroupData;
}

// SCIM provisioning

export async function listSCIMConnections(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<SCIMConnection[]> {
	const list = (await doGet('/scim-connections', opts)) as ItemsResponse<SCIMConnection>;
	return list.items ?? [];
}

// Each list in the review holds its first page of `limit` items.
export async function getSCIMConnectionReview(
	id: string,
	opts?: { fetch?: Fetcher; limit?: number; dontLogErrors?: boolean }
): Promise<SCIMConnectionReview> {
	const query = opts?.limit ? `?limit=${opts.limit}` : '';
	return (await doGet(`/scim-connections/${id}/review${query}`, {
		fetch: opts?.fetch,
		dontLogErrors: opts?.dontLogErrors
	})) as SCIMConnectionReview;
}

export async function listSCIMUsers(
	id: string,
	provisioned: boolean,
	page: { offset: number; limit: number },
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<SCIMPage<SCIMSetupUser>> {
	return (await doGet(
		`/scim-connections/${id}/users?provisioned=${provisioned}&offset=${page.offset}&limit=${page.limit}`,
		opts
	)) as SCIMPage<SCIMSetupUser>;
}

export async function listSCIMGroups(
	id: string,
	list: SCIMGroupList,
	page: { offset: number; limit: number },
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<SCIMPage<SCIMSetupGroup>> {
	return (await doGet(
		`/scim-connections/${id}/groups?list=${list}&offset=${page.offset}&limit=${page.limit}`,
		opts
	)) as SCIMPage<SCIMSetupGroup>;
}

export async function listSCIMFailures(
	id: string,
	page: { offset: number; limit: number },
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<SCIMPage<SCIMRequestFailure>> {
	return (await doGet(
		`/scim-connections/${id}/failures?offset=${page.offset}&limit=${page.limit}`,
		opts
	)) as SCIMPage<SCIMRequestFailure>;
}

export async function getSCIMEnablePreview(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<SCIMEnablePreview> {
	return (await doGet('/scim-connections/enable-preview', opts)) as SCIMEnablePreview;
}

// Enabling is permanent. The result carries the token, which is shown only once.
export async function enableSCIM(opts?: { fetch?: Fetcher }): Promise<SCIMEnableResult> {
	return (await doPost(
		'/scim-connections',
		{},
		{ ...opts, dontLogErrors: true }
	)) as SCIMEnableResult;
}

export async function deleteUnreferencedSCIMGroups(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<SCIMGroupDeletionResult> {
	return (await doPost(
		`/scim-connections/${id}/delete-unreferenced-groups`,
		{},
		{ ...opts, dontLogErrors: true }
	)) as SCIMGroupDeletionResult;
}

// Enforcing is permanent.
export async function enforceSCIM(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<SCIMEnforceResult> {
	return (await doPost(
		`/scim-connections/${id}/enforce`,
		{},
		{ ...opts, dontLogErrors: true }
	)) as SCIMEnforceResult;
}

// Issues a new token, including the first one. The result carries it, and it is shown only once.
export async function rotateSCIMToken(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<SCIMConnection> {
	return (await doPost(`/scim-connections/${id}/rotate-token`, {}, opts)) as SCIMConnection;
}

// Replaces a leaked token: the current and previous tokens stop working at once. The result
// carries the new token, which is shown only once.
export async function revokeCurrentSCIMToken(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<SCIMConnection> {
	return (await doPost(`/scim-connections/${id}/revoke-current-token`, {}, opts)) as SCIMConnection;
}

export async function revokePreviousSCIMToken(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<SCIMConnection> {
	return (await doPost(
		`/scim-connections/${id}/revoke-previous-token`,
		{},
		opts
	)) as SCIMConnection;
}

// Local auth provider users

export async function listLocalAuthUsers(opts?: {
	fetch?: Fetcher;
	signal?: AbortSignal;
}): Promise<LocalAuthUser[]> {
	const list = (await doGet('/local-auth/users', opts)) as ItemsResponse<LocalAuthUser>;
	return list.items ?? [];
}

export async function createLocalAuthUser(
	email: string,
	password: string,
	requirePasswordChange = true,
	opts?: { fetch?: Fetcher }
): Promise<LocalAuthUser> {
	return (await doPost(
		'/local-auth/users',
		{ email, password, requirePasswordChange },
		opts
	)) as LocalAuthUser;
}

export async function setLocalAuthUserPassword(
	id: string,
	password: string,
	requirePasswordChange = true,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/local-auth/users/${id}/password`, { password, requirePasswordChange }, opts);
}

export async function deleteLocalAuthUser(id: string, opts?: { fetch?: Fetcher }): Promise<void> {
	await doDelete(`/local-auth/users/${id}`, opts);
}

// Support recovery

// Returns the most recent support recovery exchange of the last 14 days, or undefined when the server
// answers an empty notice. Errors are left to the caller rather than shown as a notification.
export async function getRecoveryNotice(opts?: {
	fetch?: Fetcher;
}): Promise<RecoveryNotice | undefined> {
	const notice = (await doGet('/recovery/notice', {
		...opts,
		dontLogErrors: true
	})) as Partial<RecoveryNotice>;
	return notice.exchangedAt ? (notice as RecoveryNotice) : undefined;
}

// Bootstrap

export async function bootstrapLogin(token: string) {
	const response = (await doPost(
		'/bootstrap/login',
		{},
		{
			headers: {
				Authorization: `Bearer ${token}`
			}
		}
	)) as BootstrapStatus;
	return response;
}

export async function bootstrapLogout() {
	return doPost('/bootstrap/logout', {});
}

// Devices

export async function listDeviceClients(
	filters?: DeviceClientListFilters,
	opts?: { fetch?: Fetcher }
): Promise<DeviceClientFleetSummaryResponse> {
	const queryString = buildQueryString(filters ?? {});
	return (await doGet(
		`/devices/clients${queryString ? `?${queryString}` : ''}`,
		opts
	)) as DeviceClientFleetSummaryResponse;
}

export async function getDeviceClient(
	name: string,
	opts?: { fetch?: Fetcher }
): Promise<DeviceClientFleetSummary> {
	return (await doGet(
		`/devices/clients/${encodeURIComponent(name)}`,
		opts
	)) as DeviceClientFleetSummary;
}

export async function getDeviceMCPServerDetail(
	configHash: string,
	opts?: { fetch?: Fetcher }
): Promise<DeviceMCPServerDetail> {
	return (await doGet(
		`/devices/mcp-servers/${encodeURIComponent(configHash)}`,
		opts
	)) as DeviceMCPServerDetail;
}

export async function listDeviceMCPServerOccurrences(
	configHash: string,
	page: { limit?: number; offset?: number },
	opts?: { fetch?: Fetcher }
): Promise<DeviceMCPServerOccurrenceResponse> {
	const queryString = buildQueryString(page ?? {});
	return (await doGet(
		`/devices/mcp-servers/${encodeURIComponent(configHash)}/occurrences${queryString ? `?${queryString}` : ''}`,
		opts
	)) as DeviceMCPServerOccurrenceResponse;
}

export async function deleteDeviceScan(id: number | string): Promise<void> {
	await doDelete(`/devices/scans/${id}`);
}

export async function getDeviceScanStats(
	range?: { start?: string; end?: string },
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
): Promise<DeviceScanStats> {
	const queryString = buildQueryString(range ?? {});
	return (await doGet(
		`/devices/scan-stats${queryString ? `?${queryString}` : ''}`,
		opts
	)) as DeviceScanStats;
}

export async function listDeviceSkills(
	filters?: DeviceSkillListFilters,
	opts?: { fetch?: Fetcher }
): Promise<DeviceSkillStatResponse> {
	const queryString = buildQueryString(filters ?? {});
	return (await doGet(
		`/devices/skills${queryString ? `?${queryString}` : ''}`,
		opts
	)) as DeviceSkillStatResponse;
}

export async function getDeviceSkillDetail(
	name: string,
	opts?: { fetch?: Fetcher }
): Promise<DeviceSkillDetail> {
	return (await doGet(`/devices/skills/${encodeURIComponent(name)}`, opts)) as DeviceSkillDetail;
}

export async function listDeviceSkillOccurrences(
	name: string,
	page: { limit?: number; offset?: number },
	opts?: { fetch?: Fetcher }
): Promise<DeviceSkillOccurrenceResponse> {
	const queryString = buildQueryString(page ?? {});
	return (await doGet(
		`/devices/skills/${encodeURIComponent(name)}/occurrences${queryString ? `?${queryString}` : ''}`,
		opts
	)) as DeviceSkillOccurrenceResponse;
}

// EULA

export async function getEula(opts?: RequestOptions) {
	const response = (await doGet('/eula', {
		...opts,
		dontLogErrors: true
	})) as {
		accepted: boolean;
	};
	return response;
}

export async function acceptEula() {
	return (await doPut('/eula', {
		accepted: true
	})) as {
		accepted: boolean;
	};
}

// Product analytics

export async function getProductTelemetryConsent(
	opts?: RequestOptions
): Promise<ProductTelemetryConsent> {
	return (await doGet('/product-telemetry-consent', opts)) as ProductTelemetryConsent;
}

export async function updateProductTelemetryConsent(
	consent: boolean,
	opts?: RequestOptions
): Promise<ProductTelemetryConsent> {
	return (await doPut('/product-telemetry-consent', { consent }, opts)) as ProductTelemetryConsent;
}

// Group role assignments

export async function listGroupRoleAssignments(opts?: {
	fetch?: Fetcher;
}): Promise<GroupRoleAssignment[]> {
	const response = (await doGet('/group-role-assignments', opts)) as GroupRoleAssignmentList;
	return response.items ?? [];
}

export async function getGroupRoleAssignment(
	groupName: string,
	opts?: { fetch?: Fetcher }
): Promise<GroupRoleAssignment> {
	const response = (await doGet(
		`/group-role-assignments/${encodeURIComponent(groupName)}`,
		opts
	)) as GroupRoleAssignment;
	return response;
}

export async function createGroupRoleAssignment(
	assignment: GroupRoleAssignment,
	opts?: { fetch?: Fetcher }
): Promise<GroupRoleAssignment> {
	const response = (await doPost(
		'/group-role-assignments',
		assignment,
		opts
	)) as GroupRoleAssignment;
	return response;
}

export async function updateGroupRoleAssignment(
	groupName: string,
	assignment: GroupRoleAssignment,
	opts?: { fetch?: Fetcher }
): Promise<GroupRoleAssignment> {
	const response = (await doPut(
		`/group-role-assignments/${encodeURIComponent(groupName)}`,
		assignment,
		opts
	)) as GroupRoleAssignment;
	return response;
}

export async function deleteGroupRoleAssignment(
	groupName: string,
	opts?: { signal?: AbortSignal | undefined }
): Promise<void> {
	await doDelete(`/group-role-assignments/${encodeURIComponent(groupName)}`, opts);
}

// Image pull secrets

export async function getImagePullSecretCapability(
	opts?: RequestOptions
): Promise<ImagePullSecretCapability> {
	return (await doGet('/image-pull-secrets/capability', opts)) as ImagePullSecretCapability;
}

export async function listImagePullSecrets(opts?: RequestOptions): Promise<ImagePullSecret[]> {
	const response = (await doGet('/image-pull-secrets', opts)) as ItemsResponse<ImagePullSecret>;
	return response.items ?? [];
}

export async function getImagePullSecret(
	id: string,
	opts?: RequestOptions
): Promise<ImagePullSecret> {
	return (await doGet(`/image-pull-secrets/${id}`, opts)) as ImagePullSecret;
}

export async function createImagePullSecret(
	input: ImagePullSecretManifest,
	opts?: RequestOptions
): Promise<ImagePullSecret> {
	return (await doPost('/image-pull-secrets', input, opts)) as ImagePullSecret;
}

export async function updateImagePullSecret(
	id: string,
	input: ImagePullSecretManifest,
	opts?: RequestOptions
): Promise<ImagePullSecret> {
	return (await doPut(`/image-pull-secrets/${id}`, input, opts)) as ImagePullSecret;
}

export async function deleteImagePullSecret(id: string, opts?: RequestOptions): Promise<void> {
	await doDelete(`/image-pull-secrets/${id}`, opts);
}

// Git credentials

export async function listGitCredentials(opts?: RequestOptions): Promise<GitCredential[]> {
	const response = (await doGet('/git-credentials', opts)) as ItemsResponse<GitCredential>;
	return response.items ?? [];
}

export async function getGitCredential(id: string, opts?: RequestOptions): Promise<GitCredential> {
	return (await doGet(`/git-credentials/${id}`, opts)) as GitCredential;
}

export async function createGitCredential(
	input: GitCredentialManifest,
	opts?: RequestOptions
): Promise<GitCredential> {
	return (await doPost('/git-credentials', input, opts)) as GitCredential;
}

export async function updateGitCredential(
	id: string,
	input: GitCredentialManifest,
	opts?: RequestOptions
): Promise<GitCredential> {
	return (await doPatch(`/git-credentials/${id}`, input, opts)) as GitCredential;
}

export async function deleteGitCredential(id: string, opts?: RequestOptions): Promise<void> {
	await doDelete(`/git-credentials/${id}`, opts);
}

export async function testImagePullSecret(
	id: string,
	input: ImagePullSecretTestRequest,
	opts?: RequestOptions
): Promise<ImagePullSecretTestResponse> {
	return (await doPost(
		`/image-pull-secrets/${id}/test`,
		input,
		opts
	)) as ImagePullSecretTestResponse;
}

export async function refreshImagePullSecret(
	id: string,
	opts?: RequestOptions
): Promise<ImagePullSecretRefreshResponse> {
	return (await doPost(
		`/image-pull-secrets/${id}/refresh`,
		{},
		opts
	)) as ImagePullSecretRefreshResponse;
}

// K8s settings

export async function listK8sSettings(opts?: { fetch?: Fetcher }) {
	const response = (await doGet('/k8s-settings', opts)) as K8sSettings;
	return response;
}

export async function updateK8sSettings(settings: K8sSettings, opts?: { fetch?: Fetcher }) {
	return (await doPut('/k8s-settings', settings, opts)) as K8sSettings;
}

export async function getK8sServerDetail(
	mcpServerId: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
) {
	const response = (await doGet(`/mcp-servers/${mcpServerId}/details`, opts)) as K8sServerDetail;
	return response;
}

export async function getMcpCatalogServerK8sDetail(
	catalogID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
) {
	const response = (await doGet(
		`/mcp-catalogs/${catalogID}/servers/${mcpServerId}/details`,
		opts
	)) as K8sServerDetail;
	return response;
}

export async function restartMcpCatalogServerDeployment(
	catalogID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	await doPost(`/mcp-catalogs/${catalogID}/servers/${mcpServerId}/restart`, {}, opts);
}

export async function getMcpCatalogServerK8sSettingsStatus(
	mcpServerId: string,
	opts?: { dontLogErrors?: boolean }
) {
	const response = (await doGet(
		`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/servers/${mcpServerId}/k8s-settings-status`,
		opts
	)) as ServerK8sSettings;
	return response;
}

export async function redeployWithK8sSettings(
	mcpServerId: string,
	catalogId: string,
	opts?: { fetch?: Fetcher }
) {
	const response = await doPost(
		`/mcp-catalogs/${catalogId}/servers/${mcpServerId}/redeploy-with-k8s-settings`,
		{},
		opts
	);
	return response;
}

export async function getMCPCatalogEntryServerK8sSettingsStatus(
	entryID: string,
	serverID: string,
	opts?: { dontLogErrors?: boolean }
) {
	const response = (await doGet(
		`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/entries/${entryID}/servers/${serverID}/k8s-settings-status`,
		opts
	)) as ServerK8sSettings;
	return response;
}

export async function redeployMCPCatalogServerWithK8sSettings(
	entryID: string,
	serverID: string,
	opts?: { fetch?: Fetcher }
) {
	const response = await doPost(
		`/mcp-catalogs/${DEFAULT_MCP_CATALOG_ID}/entries/${entryID}/servers/${serverID}/redeploy-with-k8s-settings`,
		{},
		opts
	);
	return response;
}

// MCP capacity

export async function getMCPCapacity(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<MCPCapacityInfo> {
	const response = (await doGet('/mcp-capacity', opts)) as MCPCapacityInfo;
	return response;
}

export async function getMCPCatalogEntryCapacity(
	catalogID: string,
	entryID: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<MCPCapacityInfo> {
	const response = (await doGet(
		`/mcp-catalogs/${catalogID}/entries/${entryID}/mcp-capacity`,
		opts
	)) as MCPCapacityInfo;
	return response;
}

// MCP catalogs

export async function listMCPCatalogs(opts?: { fetch?: Fetcher }): Promise<MCPCatalog[]> {
	const response = (await doGet('/mcp-catalogs', opts)) as ItemsResponse<MCPCatalog>;
	return response.items ?? [];
}

export async function getMCPCatalog(id: string, opts?: { fetch?: Fetcher }): Promise<MCPCatalog> {
	const response = (await doGet(`/mcp-catalogs/${id}`, opts)) as MCPCatalog;
	return response;
}

export async function refreshMCPCatalog(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalog> {
	const response = (await doPost(`/mcp-catalogs/${id}/refresh`, {}, opts)) as MCPCatalog;
	return response;
}

export async function updateMCPCatalog(
	id: string,
	catalog: MCPCatalogManifest,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<MCPCatalog> {
	const response = (await doPut(`/mcp-catalogs/${id}`, catalog, opts)) as MCPCatalog;
	return response;
}

export async function listCatalogCategories(catalogId: string, opts?: { fetch?: Fetcher }) {
	const response = (await doGet(`/mcp-catalogs/${catalogId}/categories`, opts)) as string[];
	return response;
}

export async function listAllCatalogDeployedSingleRemoteServers(
	catalogId: string,
	opts?: { fetch?: Fetcher }
) {
	const response = (await doGet(
		`/mcp-catalogs/${catalogId}/entries/all-servers`,
		opts
	)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

// MCP catalog entries

export async function listMCPCatalogEntries(
	catalogID: string,
	opts?: { fetch?: Fetcher; all?: boolean }
): Promise<MCPCatalogEntry[]> {
	const url = opts?.all
		? `/mcp-catalogs/${catalogID}/entries?all=true`
		: `/mcp-catalogs/${catalogID}/entries`;
	const response = (await doGet(url, opts)) as ItemsResponse<MCPCatalogEntry>;
	return (
		response.items?.map((item) => {
			return {
				...item,
				isCatalogEntry: true
			};
		}) ?? []
	);
}

export async function getMCPCatalogEntry(
	catalogID: string,
	entryID: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
): Promise<MCPCatalogEntry> {
	const response = (await doGet(
		`/mcp-catalogs/${catalogID}/entries/${entryID}`,
		opts
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function createMCPCatalogEntry(
	catalogID: string,
	entry: MCPCatalogEntryServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogEntry> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/entries`,
		entry,
		opts
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function revealMCPCatalogEntry(
	catalogID: string,
	entryID: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<Record<string, string>> {
	return (await doPost(`/mcp-catalogs/${catalogID}/entries/${entryID}/reveal`, {}, opts)) as Record<
		string,
		string
	>;
}

export async function updateMCPCatalogEntry(
	catalogID: string,
	entryID: string,
	entry: MCPCatalogEntryServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogEntry> {
	const response = (await doPut(
		`/mcp-catalogs/${catalogID}/entries/${entryID}`,
		entry,
		opts
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function acceptMCPCatalogEntryOwnership(
	catalogID: string,
	entryID: string
): Promise<MCPCatalogEntry> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/entries/${entryID}/accept-ownership`,
		{}
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function deleteMCPCatalogEntry(catalogID: string, entryID: string): Promise<void> {
	await doDelete(`/mcp-catalogs/${catalogID}/entries/${entryID}`);
}

export async function getMCPCatalogEntryOAuthCredentials(
	catalogID: string,
	entryID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPServerOAuthCredentialStatus> {
	const response = (await doGet(`/mcp-catalogs/${catalogID}/entries/${entryID}/oauth-credentials`, {
		...opts,
		dontLogErrors: true
	})) as MCPServerOAuthCredentialStatus;
	return response;
}

export async function setMCPCatalogEntryOAuthCredentials(
	catalogID: string,
	entryID: string,
	credentials: MCPServerOAuthCredentialRequest,
	opts?: { fetch?: Fetcher }
): Promise<MCPServerOAuthCredentialStatus> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/entries/${entryID}/oauth-credentials`,
		credentials,
		opts
	)) as MCPServerOAuthCredentialStatus;
	return response;
}

export async function deleteMCPCatalogEntryOAuthCredentials(
	catalogID: string,
	entryID: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/mcp-catalogs/${catalogID}/entries/${entryID}/oauth-credentials`, opts);
}

export async function refreshCompositeComponents(
	catalogID: string,
	entryID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogEntry> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/entries/${entryID}/refresh-components`,
		{},
		opts
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function generateMcpCatalogEntryToolPreviews(
	catalogID: string,
	entryID: string,
	body?: {
		config?: Record<string, string>;
		url?: string;
	},
	opts?: { fetch?: Fetcher; dryRun?: boolean }
): Promise<MCPCatalogEntry> {
	const path = `/mcp-catalogs/${catalogID}/entries/${entryID}/generate-tool-previews`;
	const url = opts?.dryRun ? `${path}?dryRun=true` : path;
	const resp = await doPost(url, body ?? {}, {
		...opts,
		dontLogErrors: true
	});
	return resp as MCPCatalogEntry;
}

export async function generateMcpCompositeComponentToolPreviews(
	catalogID: string,
	compositeEntryID: string,
	componentID: string,
	body?: {
		config?: Record<string, string>;
		url?: string;
	},
	opts?: { fetch?: Fetcher; dryRun?: boolean }
): Promise<MCPCatalogEntry> {
	const path = `/mcp-catalogs/${catalogID}/entries/${compositeEntryID}/${componentID}/generate-tool-previews`;
	const url = opts?.dryRun ? `${path}?dryRun=true` : path;
	const resp = await doPost(url, body ?? {}, {
		...opts,
		dontLogErrors: true
	});
	return resp as MCPCatalogEntry;
}

export async function getMcpCatalogToolPreviewsOauth(
	catalogID: string,
	entryID: string,
	body?: {
		config?: Record<string, string>;
		url?: string;
		componentConfigs?: Record<
			string,
			{
				config?: Record<string, string>;
				url?: string;
				skip?: boolean;
			}
		>;
	},
	opts?: { fetch?: Fetcher; dryRun?: boolean }
): Promise<string | Record<string, string>> {
	try {
		const path = `/mcp-catalogs/${catalogID}/entries/${entryID}/generate-tool-previews/oauth-url`;
		const url = opts?.dryRun ? `${path}?dryRun=true` : path;
		const response = (await doPost(url, body ?? {}, {
			...opts,
			dontLogErrors: true
		})) as
			| {
					oauthURL: string;
			  }
			| Record<string, string>;

		// Check if response has oauthURL property (single server response)
		if (response && typeof response === 'object' && 'oauthURL' in response) {
			return response.oauthURL;
		}

		// Otherwise it's a map of component IDs to OAuth URLs
		return response as Record<string, string>;
	} catch (_err) {
		return '';
	}
}

export async function getMcpCompositeComponentToolPreviewsOauth(
	catalogID: string,
	compositeEntryID: string,
	componentID: string,
	body?: {
		config?: Record<string, string>;
		url?: string;
	},
	opts?: { fetch?: Fetcher; dryRun?: boolean }
): Promise<string> {
	try {
		const path = `/mcp-catalogs/${catalogID}/entries/${compositeEntryID}/${componentID}/generate-tool-previews/oauth-url`;
		const url = opts?.dryRun ? `${path}?dryRun=true` : path;
		const response = (await doPost(url, body ?? {}, {
			...opts,
			dontLogErrors: true
		})) as {
			oauthURL: string;
		};
		return response.oauthURL;
	} catch (_err) {
		return '';
	}
}

export async function listMCPServersForEntry(
	catalogID: string,
	entryID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer[]> {
	const response = (await doGet(
		`/mcp-catalogs/${catalogID}/entries/${entryID}/servers`,
		opts
	)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

// MCP catalog servers

export async function listMCPCatalogServers(
	catalogID: string,
	opts?: { fetch?: Fetcher; all?: boolean }
): Promise<MCPCatalogServer[]> {
	const url = opts?.all
		? `/mcp-catalogs/${catalogID}/servers?all=true`
		: `/mcp-catalogs/${catalogID}/servers`;
	const response = (await doGet(url, opts)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

export async function getMCPCatalogServer(
	catalogID: string,
	serverID: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
): Promise<MCPCatalogServer> {
	const response = (await doGet(
		`/mcp-catalogs/${catalogID}/servers/${serverID}`,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function createMCPCatalogServer(
	catalogID: string,
	server: MCPCatalogServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/servers`,
		server,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function deployMultiUserCatalogEntry(
	catalogID: string,
	catalogEntryID: string,
	server?: {
		manifest?: { env?: MCPSubField[]; remoteConfig?: { url?: string; headers?: MCPSubField[] } };
		alias?: string;
	},
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/servers`,
		{ ...server, catalogEntryID },
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function updateMCPCatalogServer(
	catalogID: string,
	serverID: string,
	server: MCPCatalogServerManifest['manifest'],
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPut(
		`/mcp-catalogs/${catalogID}/servers/${serverID}`,
		server,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function deleteMCPCatalogServer(catalogID: string, serverID: string): Promise<void> {
	await doDelete(`/mcp-catalogs/${catalogID}/servers/${serverID}`);
}

export async function listMcpCatalogServerInstances(
	catalogId: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	const response = (await doGet(
		`/mcp-catalogs/${catalogId}/servers/${mcpServerId}/instances`,
		opts
	)) as ItemsResponse<MCPServerInstance>;
	return response.items ?? [];
}

export async function configureMCPCatalogServer(
	catalogID: string,
	serverID: string,
	envs: Record<string, string>,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/servers/${serverID}/configure`,
		envs,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function deconfigureMCPCatalogServer(
	catalogID: string,
	serverID: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/mcp-catalogs/${catalogID}/servers/${serverID}/deconfigure`, {}, opts);
}

export async function updateMCPCatalogServerAlias(
	catalogID: string,
	serverID: string,
	alias: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPut(`/mcp-catalogs/${catalogID}/servers/${serverID}/alias`, { alias }, opts);
}

export async function revealMcpCatalogServer(
	catalogID: string,
	serverID: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<Record<string, string>> {
	const response = (await doPost(
		`/mcp-catalogs/${catalogID}/servers/${serverID}/reveal`,
		{},
		{
			...opts,
			dontLogErrors: true
		}
	)) as Record<string, string>;
	return response;
}

export async function getMCPCatalogServerOAuthURL(
	catalogID: string,
	serverID: string,
	opts?: { signal?: AbortSignal }
): Promise<string> {
	try {
		const response = (await doGet(`/mcp-catalogs/${catalogID}/servers/${serverID}/oauth-url`, {
			dontLogErrors: true,
			signal: opts?.signal
		})) as {
			oauthURL: string;
		};
		return response.oauthURL;
	} catch (_err) {
		return '';
	}
}

// MCP filters

export async function listMCPFilters(opts?: { fetch?: Fetcher }) {
	const response = (await doGet('/mcp-webhook-validations', opts)) as ItemsResponse<MCPFilter>;
	return response.items ?? [];
}

export async function getMCPFilter(id: string, opts?: { fetch?: Fetcher }) {
	return (await doGet(`/mcp-webhook-validations/${id}`, opts)) as MCPFilter;
}

export async function createMCPFilter(filter: MCPFilterManifest, opts?: { fetch?: Fetcher }) {
	return (await doPost('/mcp-webhook-validations', filter, opts)) as MCPFilter;
}

export async function updateMCPFilter(
	id: string,
	filter: MCPFilterManifest,
	opts?: { fetch?: Fetcher }
) {
	return (await doPut(`/mcp-webhook-validations/${id}`, filter, opts)) as MCPFilter;
}

export async function deleteMCPFilter(id: string, opts?: { keepalive?: boolean }) {
	await doDelete(`/mcp-webhook-validations/${id}`, {
		keepalive: opts?.keepalive,
		dontLogErrors: opts?.keepalive
	});
}

export async function configureMCPFilter(
	id: string,
	envs: Record<string, string>,
	opts?: { fetch?: Fetcher }
): Promise<MCPFilter> {
	return (await doPost(`/mcp-webhook-validations/${id}/configure`, envs, opts)) as MCPFilter;
}

export async function deconfigureMCPFilter(id: string, opts?: { fetch?: Fetcher }): Promise<void> {
	await doPost(`/mcp-webhook-validations/${id}/deconfigure`, {}, opts);
}

export async function launchMCPFilter(id: string): Promise<{
	success: boolean;
	message?: string;
	code?: number;
}> {
	try {
		await doPost(`/mcp-webhook-validations/${id}/launch`, {}, { dontLogErrors: true });
		return {
			success: true
		};
	} catch (err) {
		if (err instanceof Error) {
			return {
				success: false,
				message: err.message,
				code: err instanceof HttpError ? err.statusCode : 500
			};
		}

		throw err;
	}
}

export async function revealMCPFilter(
	id: string,
	opts?: { dontLogErrors?: boolean }
): Promise<Record<string, string>> {
	return doPost(`/mcp-webhook-validations/${id}/reveal`, {}, opts) as Promise<
		Record<string, string>
	>;
}

export async function restartMCPFilter(id: string, opts?: { fetch?: Fetcher }): Promise<void> {
	await doPost(`/mcp-webhook-validations/${id}/restart`, {}, opts);
}

// Guardrail filters run in-process with guardrails, which are managed under the LLM gateway
// guardrails API.

export async function listMCPGuardrails(opts?: { fetch?: Fetcher }): Promise<MCPGuardrail[]> {
	const response = (await doGet('/llm-gateway/guardrails', opts)) as {
		items: MCPGuardrail[] | null;
	};
	return response.items ?? [];
}

export async function listMCPGuardrailProviders(opts?: {
	fetch?: Fetcher;
}): Promise<MCPGuardrailProvider[]> {
	const response = (await doGet('/llm-gateway/guardrails/providers', opts)) as {
		items: MCPGuardrailProvider[] | null;
	};
	return response.items ?? [];
}

export async function validateMCPGuardrailCondition(
	condition: string,
	opts?: { dontLogErrors?: boolean }
): Promise<{ valid: boolean; error?: string }> {
	return (await doPost(
		'/llm-gateway/guardrails/validate-condition',
		{ target: 'mcp', condition },
		opts
	)) as { valid: boolean; error?: string };
}

export async function getMCPFilterDetails(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
) {
	const response = (await doGet(`/mcp-webhook-validations/${id}/details`, opts)) as K8sServerDetail;
	return response;
}

// MCP servers

export async function getMCPServer(
	serverID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doGet(`/mcp-servers/${serverID}`, opts)) as MCPCatalogServer;
	return response;
}

export async function getMCPServerById(
	serverID: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<MCPCatalogServer> {
	const response = (await doGet(`/mcp-servers/${serverID}`, opts)) as MCPCatalogServer;
	return response;
}

type OAuthDebuggerServer = Pick<MCPCatalogServer, 'id' | 'mcpCatalogID' | 'powerUserWorkspaceID'>;

// The OAuth debugger routes are scoped like the server they debug; the backend rejects a
// catalog or workspace server requested through another scope.
export function oauthDebuggerPath(server: OAuthDebuggerServer): string {
	if (server.powerUserWorkspaceID) {
		return `/workspaces/${server.powerUserWorkspaceID}/servers/${server.id}/oauth-debugger`;
	}
	if (server.mcpCatalogID) {
		return `/mcp-catalogs/${server.mcpCatalogID}/servers/${server.id}/oauth-debugger`;
	}
	return `/mcp-servers/${server.id}/oauth-debugger`;
}

// The entry OAuth debugger runs against a temporary instance of a catalog or workspace entry.
export function oauthDebuggerEntryPath(
	entity: 'catalog' | 'workspace',
	scopeID: string,
	entryID: string
): string {
	const scope = entity === 'workspace' ? 'workspaces' : 'mcp-catalogs';
	return `/${scope}/${scopeID}/entries/${entryID}/oauth-debugger`;
}

export async function discoverOAuthDebuggerEntryMetadata(
	path: string,
	body: OAuthDebuggerEntryConfig,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<OAuthMetadata> {
	return (await doPost(`${path}/metadata`, body, opts)) as OAuthMetadata;
}

export async function registerMcpServerOAuthDebuggerClient(
	path: string,
	body: OAuthDebuggerEntryConfig = {},
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<OAuthDebuggerRegisterClientResponse> {
	return (await doPost(`${path}/client`, body, opts)) as OAuthDebuggerRegisterClientResponse;
}

export async function getMCPServerOAuthDebuggerAuthorizationURL(
	path: string,
	body: OAuthDebuggerAuthorizationURLRequest & OAuthDebuggerEntryConfig,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<OAuthDebuggerAuthorizationURL> {
	return (await doPost(`${path}/authorization-url`, body, opts)) as OAuthDebuggerAuthorizationURL;
}

export async function exchangeMCPServerOAuthDebuggerToken(
	path: string,
	body: OAuthDebuggerTokenRequest & OAuthDebuggerEntryConfig,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<OAuthToken> {
	return (await doPost(`${path}/token`, body, opts)) as OAuthToken;
}

// MCP tunnels

export async function createMCPTunnel(
	input: MCPTunnelManifest,
	opts?: RequestOptions
): Promise<MCPTunnel> {
	return (await doPost('/mcp-tunnels', input, opts)) as MCPTunnel;
}

export async function deleteMCPTunnel(id: string, opts?: RequestOptions): Promise<void> {
	await doDelete(`/mcp-tunnels/${id}`, opts);
}

export async function getMCPTunnel(id: string, opts?: RequestOptions): Promise<MCPTunnel> {
	return (await doGet(`/mcp-tunnels/${id}`, opts)) as MCPTunnel;
}

export async function listMCPTunnels(opts?: RequestOptions): Promise<MCPTunnel[]> {
	const response = (await doGet('/mcp-tunnels', opts)) as ItemsResponse<MCPTunnel>;
	return response.items ?? [];
}

function catalogEntryTunnelPath(catalogID: string, sourceURL: string, entryKey: string) {
	return `/mcp-catalogs/${catalogID}/entries/by-key/${encodeURIComponent(entryKey)}/tunnel?sourceURL=${encodeURIComponent(sourceURL)}`;
}

// getCatalogEntryTunnelAssignment returns undefined when the Git-synced entry has no tunnel assignment.
export async function getCatalogEntryTunnelAssignment(
	catalogID: string,
	sourceURL: string,
	entryKey: string,
	opts?: RequestOptions
): Promise<CatalogEntryTunnelAssignment | undefined> {
	try {
		return (await doGet(catalogEntryTunnelPath(catalogID, sourceURL, entryKey), {
			...opts,
			dontLogErrors: true
		})) as CatalogEntryTunnelAssignment;
	} catch (err) {
		if (err instanceof HttpError && err.statusCode === 404) return undefined;
		throw err;
	}
}

export async function putCatalogEntryTunnelAssignment(
	catalogID: string,
	sourceURL: string,
	entryKey: string,
	body: { tunnelName: string; expectedURL: string }
): Promise<CatalogEntryTunnelAssignment> {
	return (await doPut(catalogEntryTunnelPath(catalogID, sourceURL, entryKey), body, {
		dontLogErrors: true
	})) as CatalogEntryTunnelAssignment;
}

export async function deleteCatalogEntryTunnelAssignment(
	catalogID: string,
	sourceURL: string,
	entryKey: string
): Promise<void> {
	await doDelete(catalogEntryTunnelPath(catalogID, sourceURL, entryKey), { dontLogErrors: true });
}

export async function listTunnelConnections(opts?: RequestOptions): Promise<TunnelConnection[]> {
	const response = (await doGet('/tunnels', opts)) as ItemsResponse<TunnelConnection>;
	return response.items ?? [];
}

export async function rotateMCPTunnelSecret(id: string, opts?: RequestOptions): Promise<MCPTunnel> {
	return (await doPost(`/mcp-tunnels/${id}/rotate-secret`, {}, opts)) as MCPTunnel;
}

export async function updateMCPTunnel(
	id: string,
	input: MCPTunnelManifest,
	opts?: RequestOptions
): Promise<MCPTunnel> {
	return (await doPut(`/mcp-tunnels/${id}`, input, opts)) as MCPTunnel;
}

// Model access policies

export async function listModelAccessPolicies(opts?: {
	fetch?: Fetcher;
}): Promise<ModelAccessPolicy[]> {
	const response = (await doGet(
		'/model-access-policies',
		opts
	)) as ItemsResponse<ModelAccessPolicy>;
	return response.items ?? [];
}

export async function getModelAccessPolicy(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<ModelAccessPolicy> {
	const response = (await doGet(`/model-access-policies/${id}`, opts)) as ModelAccessPolicy;
	return response;
}

export async function createModelAccessPolicy(
	rule: ModelAccessPolicyManifest
): Promise<ModelAccessPolicy> {
	const response = (await doPost('/model-access-policies', rule)) as ModelAccessPolicy;
	return response;
}

export async function updateModelAccessPolicy(
	id: string,
	rule: ModelAccessPolicyManifest
): Promise<ModelAccessPolicy> {
	return (await doPut(`/model-access-policies/${id}`, rule)) as ModelAccessPolicy;
}

export async function deleteModelAccessPolicy(id: string): Promise<void> {
	await doDelete(`/model-access-policies/${id}`);
}

// Model providers

export async function listModelProviders(opts?: { fetch?: Fetcher }): Promise<ModelProvider[]> {
	const response = (await doGet('/model-providers', opts)) as ItemsResponse<ModelProvider>;
	return response.items ?? [];
}

// Registry discovery
export async function getRegistrySettings(opts?: RequestOptions): Promise<RegistrySettings> {
	return (await doGet('/registry-settings', opts)) as RegistrySettings;
}

export async function updateRegistrySettings(
	settings: RegistrySettings,
	opts?: RequestOptions
): Promise<RegistrySettings> {
	return (await doPut('/registry-settings', settings, opts)) as RegistrySettings;
}

// Model proxy

export async function getModelProxySettings(opts?: RequestOptions): Promise<ModelProxySettings> {
	return (await doGet('/model-proxy', opts)) as ModelProxySettings;
}

export async function getModelProxyUsage(opts?: RequestOptions): Promise<ModelProxyUsage> {
	return (await doGet('/model-proxy/usage', opts)) as ModelProxyUsage;
}

export async function updateModelProxySettings(
	settings: ModelProxySettingsUpdateManifest,
	opts?: RequestOptions
): Promise<ModelProxySettings> {
	return (await doPut('/model-proxy', settings, opts)) as ModelProxySettings;
}

// Models

export async function listModels(opts?: { fetch?: Fetcher; all?: boolean }): Promise<Model[]> {
	const url = opts?.all ? '/models?all=true' : '/models';
	const response = (await doGet(url, opts)) as ItemsResponse<Model>;
	return response.items ?? [];
}

export async function updateModel(modelID: string, model: Model): Promise<void> {
	await doPut(`/models/${modelID}`, model);
}

export async function updateDefaultModelAlias(
	alias: ModelAlias,
	defaultModelAlias: DefaultModelAlias
): Promise<void> {
	await doPut(`/default-model-aliases/${alias}`, defaultModelAlias);
}

// Setup

export async function initiateTempLogin(authProviderName: string, authProviderNamespace?: string) {
	const response = (await doPost('/setup/initiate-temp-login', {
		authProviderName,
		authProviderNamespace
	})) as {
		redirectUrl: string;
		tokenId: string;
	};
	return response;
}

export async function getTempUser() {
	const response = (await doGet('/setup/temp-user')) as TempUser;
	return response;
}

export async function confirmTempUserAsOwner(email: string) {
	const response = (await doPost('/setup/confirm-owner', { email })) as {
		success: boolean;
		userId: number;
		email: string;
		message: string;
	};
	return response;
}

export async function createLocalOwner(email: string, password: string) {
	return (await doPost(
		'/setup/local-owner',
		{ email, password },
		{
			dontLogErrors: true
		}
	)) as { email: string; redirect: string };
}

export async function cancelTempLogin() {
	await doPost(
		'/setup/cancel-temp-login',
		{},
		{
			dontLogErrors: true
		}
	);
}

// Skills

export async function listAllSkills(opts?: {
	fetch?: Fetcher;
	query?: string;
	repoId?: string;
	limit?: number;
	dontLogErrors?: boolean;
}): Promise<Skill[]> {
	const params = new URLSearchParams();
	params.set('all', 'true');
	params.set('limit', String(opts?.limit ?? 200));
	if (opts?.query != null) params.set('q', opts.query);
	if (opts?.repoId != null) params.set('repoID', opts.repoId);
	const queryString = params.toString();
	const url = queryString ? `/skills?${queryString}` : '/skills';
	const response = (await doGet(url, opts)) as ItemsResponse<Skill>;
	return response.items ?? [];
}

export async function getSkillPreview(id: string, opts?: { fetch?: Fetcher }): Promise<string> {
	const response = (await doGet(`/skills/${id}/preview`, { ...opts, text: true })) as string;
	return response;
}

export async function listSkillRepositories(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<SkillRepository[]> {
	const response = (await doGet('/skill-repositories', opts)) as ItemsResponse<SkillRepository>;
	return response.items ?? [];
}

export async function getSkillRepository(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<SkillRepository> {
	const response = (await doGet(`/skill-repositories/${id}`, opts)) as SkillRepository;
	return response;
}

export async function createSkillRepository(
	request: SkillRepositoryManifest,
	opts?: { fetch?: Fetcher }
): Promise<SkillRepository> {
	const response = (await doPost('/skill-repositories', request, opts)) as SkillRepository;
	return response;
}

export async function updateSkillRepository(
	id: string,
	request: SkillRepositoryManifest,
	opts?: { fetch?: Fetcher }
): Promise<SkillRepository> {
	const response = (await doPut(`/skill-repositories/${id}`, request, opts)) as SkillRepository;
	return response;
}

export async function deleteSkillRepository(
	id: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/skill-repositories/${id}`, opts);
}

export async function refreshSkillRepository(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/skill-repositories/${id}/refresh`, {}, opts);
}

// Skill access policies

export async function listSkillAccessPolicies(opts?: {
	fetch?: Fetcher;
}): Promise<SkillAccessPolicy[]> {
	const response = (await doGet('/skill-access-rules', opts)) as ItemsResponse<SkillAccessPolicy>;
	return response.items ?? [];
}

export async function getSkillAccessPolicy(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<SkillAccessPolicy> {
	const response = (await doGet(`/skill-access-rules/${id}`, opts)) as SkillAccessPolicy;
	return response;
}

export async function createSkillAccessPolicy(
	request: SkillAccessPolicyManifest,
	opts?: { fetch?: Fetcher }
): Promise<SkillAccessPolicy> {
	const response = (await doPost('/skill-access-rules', request, opts)) as SkillAccessPolicy;
	return response;
}

export async function updateSkillAccessPolicy(
	id: string,
	request: SkillAccessPolicyManifest,
	opts?: { fetch?: Fetcher }
): Promise<SkillAccessPolicy> {
	const response = (await doPut(`/skill-access-rules/${id}`, request, opts)) as SkillAccessPolicy;
	return response;
}

export async function deleteSkillAccessPolicy(
	id: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/skill-access-rules/${id}`, opts);
}

// Storage credentials

export async function getStorageCredentials() {
	const response = (await doGet('/storage-credentials', {
		dontLogErrors: true
	})) as StorageCredentials;
	return response;
}

export async function configureStorageCredentials(
	request: StorageCredentials,
	opts?: { fetch?: Fetcher }
) {
	const response = await doPost('/storage-credentials', request, opts);
	return response;
}

export async function deleteStorageCredentials(
	opts?:
		| {
				signal?: AbortSignal | undefined;
		  }
		| undefined
) {
	const response = await doDelete('/storage-credentials', opts);
	return response;
}

export async function testStorageCredentials(
	request: StorageCredentials,
	opts?: { fetch?: Fetcher }
) {
	const response = await doPost('/storage-credentials/test', request, opts);
	return response;
}

// System MCP catalogs

export async function listSystemMCPCatalogs(opts?: {
	fetch?: Fetcher;
}): Promise<SystemMCPCatalog[]> {
	const response = (await doGet('/system-mcp-catalogs', opts)) as ItemsResponse<SystemMCPCatalog>;
	return response.items ?? [];
}

export async function getSystemMCPCatalog(
	catalogId: string,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPCatalog> {
	return (await doGet(`/system-mcp-catalogs/${catalogId}`, opts)) as SystemMCPCatalog;
}

export async function createSystemMCPCatalog(
	manifest: SystemMCPCatalogManifest,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPCatalog> {
	return (await doPost('/system-mcp-catalogs', manifest, opts)) as SystemMCPCatalog;
}

export async function updateSystemMCPCatalog(
	catalogId: string,
	manifest: SystemMCPCatalogManifest,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPCatalog> {
	return (await doPut(`/system-mcp-catalogs/${catalogId}`, manifest, opts)) as SystemMCPCatalog;
}

export async function deleteSystemMCPCatalog(
	catalogId: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/system-mcp-catalogs/${catalogId}`, opts);
}

export async function refreshSystemMCPCatalog(
	catalogId: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/system-mcp-catalogs/${catalogId}/refresh`, {}, opts);
}

export async function listSystemMCPCatalogEntries(
	catalogId: string,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServerCatalogEntry[]> {
	const response = (await doGet(
		`/system-mcp-catalogs/${catalogId}/entries`,
		opts
	)) as ItemsResponse<SystemMCPServerCatalogEntry>;
	return response.items ?? [];
}

export async function createSystemMCPCatalogEntry(
	catalogId: string,
	manifest: SystemMCPServerCatalogEntryManifest,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServerCatalogEntry> {
	return (await doPost(
		`/system-mcp-catalogs/${catalogId}/entries`,
		manifest,
		opts
	)) as SystemMCPServerCatalogEntry;
}

export async function getSystemMCPCatalogEntry(
	catalogId: string,
	entryId: string,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServerCatalogEntry> {
	return (await doGet(
		`/system-mcp-catalogs/${catalogId}/entries/${entryId}`,
		opts
	)) as SystemMCPServerCatalogEntry;
}

export async function updateSystemMCPCatalogEntry(
	catalogId: string,
	entryId: string,
	manifest: SystemMCPServerCatalogEntryManifest,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServerCatalogEntry> {
	return (await doPut(
		`/system-mcp-catalogs/${catalogId}/entries/${entryId}`,
		manifest,
		opts
	)) as SystemMCPServerCatalogEntry;
}

export async function deleteSystemMCPCatalogEntry(
	catalogId: string,
	entryId: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/system-mcp-catalogs/${catalogId}/entries/${entryId}`, opts);
}

// System MCP servers

export async function listSystemMCPServers(opts?: { fetch?: Fetcher }): Promise<SystemMCPServer[]> {
	const response = (await doGet('/system-mcp-servers', opts)) as ItemsResponse<SystemMCPServer>;
	return response.items ?? [];
}

export async function getSystemMCPServer(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServer> {
	return (await doGet(`/system-mcp-servers/${id}`, opts)) as SystemMCPServer;
}

export async function createSystemMCPServer(
	manifest: SystemMCPServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServer> {
	return (await doPost('/system-mcp-servers', manifest, opts)) as SystemMCPServer;
}

export async function updateSystemMCPServer(
	id: string,
	manifest: SystemMCPServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServer> {
	return (await doPut(`/system-mcp-servers/${id}`, manifest, opts)) as SystemMCPServer;
}

export async function deleteSystemMCPServer(
	id: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/system-mcp-servers/${id}`, opts);
}

export async function configureSystemMCPServer(
	id: string,
	envVars: Record<string, string>,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServer> {
	return (await doPost(`/system-mcp-servers/${id}/configure`, envVars, opts)) as SystemMCPServer;
}

export async function deconfigureSystemMCPServer(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<SystemMCPServer> {
	return (await doPost(`/system-mcp-servers/${id}/deconfigure`, {}, opts)) as SystemMCPServer;
}

export async function restartSystemMCPServer(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/system-mcp-servers/${id}/restart`, {}, opts);
}

export async function revealSystemMCPServerCredentials(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<Record<string, string>> {
	return (await doPost(`/system-mcp-servers/${id}/reveal`, {}, opts)) as Record<string, string>;
}

export async function getSystemMCPServerDetails(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<K8sServerDetail> {
	return (await doGet(`/system-mcp-servers/${id}/details`, opts)) as K8sServerDetail;
}

export async function getSystemMCPServerTools(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPServerTool[]> {
	return (await doGet(`/system-mcp-servers/${id}/tools`, opts)) as MCPServerTool[];
}

// Token usage

function formatTokenUsageDate(d: Date | string): string {
	return typeof d === 'string' ? d : d.toISOString();
}

function tokenUsageQueryString(timeRange: TokenUsageTimeRange): string {
	const parts = [
		`start=${encodeURIComponent(formatTokenUsageDate(timeRange.start))}`,
		`end=${encodeURIComponent(formatTokenUsageDate(timeRange.end))}`
	];
	return parts.join('&');
}

/** Returns token usage for all users in the time range as a flat list. */

function unwrapTokenUsageList(response: unknown): TokenUsage[] {
	if (Array.isArray(response)) return response;
	const list = response as { items?: TokenUsage[] };
	return list?.items ?? [];
}

export async function listTotalTokenUsage(
	timeRange: TokenUsageTimeRange,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
) {
	const queryString = tokenUsageQueryString(timeRange);
	const response = await doGet(`/total-token-usage?${queryString}`, opts);
	return response as TotalTokenUsage;
}

export async function listTokenUsage(
	timeRange: TokenUsageTimeRange,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<TokenUsage[]> {
	const queryString = tokenUsageQueryString(timeRange);
	const response = await doGet(`/token-usage?${queryString}`, opts);
	return unwrapTokenUsageList(response);
}

/** Returns request, latency, token and spend statistics for LLM gateway requests in the time range. */
export async function getTokenUsageStats(
	timeRange: TokenUsageTimeRange,
	filters: TokenUsageStatsFilters = {},
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
): Promise<TokenUsageStats> {
	const params = new URLSearchParams(tokenUsageQueryString(timeRange));
	for (const id of filters.userIDs ?? []) params.append('user_id', id);
	if (filters.includeOnBehalfOf) params.set('include_on_behalf_of', 'true');
	for (const id of filters.onBehalfOf ?? []) params.append('on_behalf_of', id);
	for (const model of filters.models ?? []) params.append('model', model);
	for (const id of filters.apiKeyIDs ?? []) params.append('api_key_id', id);
	return (await doGet(`/token-usage-stats?${params}`, opts)) as TokenUsageStats;
}

export async function listTotalTokenUsageForUser(userId: string, opts?: { fetch?: Fetcher }) {
	const response = await doGet(`/users/${userId}/total-token-usage`, opts);
	return response;
}

export async function listTokenUsageForUser(
	userId: string,
	timeRange: TokenUsageTimeRange,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<TokenUsage[]> {
	const queryString = tokenUsageQueryString(timeRange);
	const response = await doGet(`/users/${userId}/token-usage?${queryString}`, opts);
	return unwrapTokenUsageList(response);
}

// User default role settings

export async function getDefaultUsersRoleSettings(opts?: { fetch?: Fetcher }) {
	const response = (await doGet('/user-default-role-settings', opts)) as { role: number };
	return response.role;
}

export async function updateDefaultUsersRoleSettings(role: number, opts?: { fetch?: Fetcher }) {
	await doPost('/user-default-role-settings', { role }, opts);
}

// Users

export async function updateUserRole(
	userID: string,
	role: number,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPatch(`/users/${userID}`, { role }, opts);
}

export async function deleteUser(userID: string): Promise<void> {
	await doDelete(`/users/${userID}`);
}

// Restores a disabled user's access. Refused while SCIM manages the user.
export async function enableUser(userID: string): Promise<void> {
	await doPost(`/users/${userID}/enable`, {});
}

// Workspaces

export async function listAllUserWorkspaceCatalogEntries(opts?: { fetch?: Fetcher }) {
	const response = (await doGet(`/workspaces/all-entries`, opts)) as ItemsResponse<MCPCatalogEntry>;
	return (
		response.items?.map((item) => {
			return {
				...item,
				isCatalogEntry: true
			};
		}) ?? []
	);
}

export async function listAllWorkspaceDeployedSingleRemoteServers(opts?: { fetch?: Fetcher }) {
	const response = (await doGet(
		`/workspaces/all-entries/all-servers`,
		opts
	)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

export async function listAllUserWorkspaceMCPServers(opts?: { fetch?: Fetcher }) {
	const response = (await doGet(
		`/workspaces/all-servers`,
		opts
	)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

export async function listAllUserWorkspaceAccessControlRules(opts?: { fetch?: Fetcher }) {
	const response = (await doGet(
		`/workspaces/all-access-control-rules`,
		opts
	)) as ItemsResponse<AccessControlRule>;
	return response.items ?? [];
}

// License

export async function deleteLicense(): Promise<void> {
	await doDelete('/license');
}

export async function recheckLicense(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<License> {
	return (await doPost('/license', {}, opts)) as License;
}

export async function updateLicense(
	manifest: LicenseManifest,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<License> {
	return (await doPut('/license', manifest, opts)) as License;
}

export async function manageBilling(opts?: { dontLogErrors?: boolean }): Promise<BillingSession> {
	return (await doPost('/license/manage', {}, opts)) as BillingSession;
}

export async function createCommunityLicense(
	enrollment: CommunityLicenseEnrollment,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<License> {
	return (await doPost('/license/community', enrollment, opts)) as License;
}

// MDM configurations

export async function listMDMConfigurations(opts?: {
	fetch?: Fetcher;
}): Promise<MDMConfiguration[]> {
	const response = (await doGet('/mdm/configurations', opts)) as {
		items: MDMConfiguration[] | null;
	};
	return response.items ?? [];
}

export async function createMDMConfiguration(
	input: MDMConfigurationInput
): Promise<MDMConfiguration> {
	return (await doPost('/mdm/configurations', input, {
		dontLogErrors: true
	})) as MDMConfiguration;
}

export async function updateMDMConfiguration(
	id: number,
	input: MDMConfigurationInput
): Promise<MDMConfiguration> {
	return (await doPut(`/mdm/configurations/${id}`, input, {
		dontLogErrors: true
	})) as MDMConfiguration;
}

export async function deleteMDMConfiguration(id: number): Promise<void> {
	await doDelete(`/mdm/configurations/${id}`);
}

export async function listMDMEnrollmentKeys(
	configurationId: number,
	opts?: { fetch?: Fetcher }
): Promise<MDMEnrollmentKey[]> {
	const response = (await doGet(
		`/mdm/configurations/${configurationId}/enrollment-keys`,
		opts
	)) as {
		items: MDMEnrollmentKey[] | null;
	};
	return response.items ?? [];
}

export async function createMDMEnrollmentKey(
	configurationId: number,
	input: { name?: string; expiresAt?: string }
): Promise<MDMEnrollmentKeyCreateResponse> {
	return (await doPost(
		`/mdm/configurations/${configurationId}/enrollment-keys`,
		input
	)) as MDMEnrollmentKeyCreateResponse;
}

export async function deleteMDMEnrollmentKey(
	configurationId: number,
	keyId: number
): Promise<void> {
	await doDelete(`/mdm/configurations/${configurationId}/enrollment-keys/${keyId}`);
}

export async function listMDMDevices(
	configurationId: number,
	opts?: { fetch?: Fetcher }
): Promise<MDMDevice[]> {
	const response = (await doGet(`/mdm/configurations/${configurationId}/devices`, opts)) as {
		items: MDMDevice[] | null;
	};
	return response.items ?? [];
}

export async function listAllMDMDevices(opts?: { fetch?: Fetcher }): Promise<MDMDevice[]> {
	const response = (await doGet('/mdm/devices', opts)) as { items: MDMDevice[] | null };
	return response.items ?? [];
}

export async function deleteMDMDevice(
	deviceID: string,
	opts?: { deleteScans?: boolean }
): Promise<void> {
	const query = opts?.deleteScans ? '?deleteScans=true' : '';
	await doDelete(`/mdm/devices/${encodeURIComponent(deviceID)}${query}`);
}

export async function getMDMConfiguration(
	id: number | string,
	opts?: { fetch?: Fetcher }
): Promise<MDMConfiguration> {
	return (await doGet(`/mdm/configurations/${id}`, opts)) as MDMConfiguration;
}

export async function updateMDMConfigurationEnforcement(
	id: number,
	input: MDMConfigurationEnforcementInput,
	opts?: { fetch?: Fetcher }
): Promise<MDMConfiguration> {
	return (await doPut(`/mdm/configurations/${id}/enforcement`, input, opts)) as MDMConfiguration;
}

// Enforcement events

export async function listEnforcementDecisions(
	filters?: EnforcementDecisionURLFilters,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<PaginatedResponse<EnforcementDecisionEvent>> {
	const queryString = buildQueryString(filters ?? {});
	return (await doGet(
		`/enforcement-decisions${queryString ? `?${queryString}` : ''}`,
		opts
	)) as PaginatedResponse<EnforcementDecisionEvent>;
}

export async function getEnforcementDecision(
	id: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<EnforcementDecisionEvent> {
	return (await doGet(
		`/enforcement-decisions/${encodeURIComponent(id)}`,
		opts
	)) as EnforcementDecisionEvent;
}

export async function checkEnforcementDecisionAllowlist(
	id: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<EnforcementDecisionAllowlistCheck> {
	return (await doGet(
		`/enforcement-decisions/allowlist-check/${encodeURIComponent(id)}`,
		opts
	)) as EnforcementDecisionAllowlistCheck;
}

export async function listEnforcementDecisionFilterOptions(
	filter: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal } & Partial<EnforcementDecisionURLFilters>
): Promise<{ options: string[] }> {
	const { fetch: fetchFn, signal, ...filters } = opts ?? {};
	const queryString = buildQueryString({
		...filters,
		limit: AUDIT_LOG_FILTER_OPTIONS_LIMIT
	});
	return (await doGet(
		`/enforcement-decisions/filter-options/${filter}${queryString ? `?${queryString}` : ''}`,
		{ fetch: fetchFn, signal }
	)) as { options: string[] };
}

// parseContentDispositionFilename pulls the download filename out of a
// Content-Disposition header, preferring the RFC 5987 filename* form.
function parseContentDispositionFilename(header: string | null): string | undefined {
	if (!header) return undefined;
	const encoded = header.match(/filename\*=(?:UTF-8'')?([^;]+)/i);
	if (encoded) {
		try {
			return decodeURIComponent(encoded[1].trim().replace(/^"|"$/g, ''));
		} catch {
			// Fall back to the plain filename form below.
		}
	}
	const plain = header.match(/filename="?([^";]+)"?/i);
	return plain ? plain[1].trim() : undefined;
}

export async function getMDMAssetSource(opts?: { fetch?: Fetcher }): Promise<MDMAssetSource> {
	return (await doGet('/mdm/asset-source', {
		...opts,
		dontLogErrors: true
	})) as MDMAssetSource;
}

export async function refreshMDMAssetSource(opts?: { fetch?: Fetcher }): Promise<void> {
	await doPost('/mdm/asset-source/refresh', {}, opts);
}

export async function listMDMAssets(opts?: { fetch?: Fetcher }): Promise<MDMAsset[]> {
	const response = (await doGet('/mdm/assets', {
		...opts,
		dontLogErrors: true
	})) as MDMAssetList;
	return response.items ?? [];
}

// Downloads one already-rendered artifact. The bundle carries no credentials;
// an administrator supplies an enrollment key according to its instructions.
export async function downloadMDMConfig(
	configurationId: number,
	slug: string,
	reqOpts?: RequestOptions
): Promise<{ blob: Blob; filename: string }> {
	const resp = await doGetForResponse(
		`/mdm/configurations/${configurationId}/download/${encodeURIComponent(slug)}`,
		reqOpts
	);
	const blob = await resp.blob();
	const filename =
		parseContentDispositionFilename(resp.headers.get('content-disposition')) ??
		`obot-sentry-config-${configurationId}.zip`;
	return { blob, filename };
}

// vMCPs

export async function listAllVMCPInstances(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<VMCPInstance[]> {
	const response = (await doGet('/vmcp-instances?all=true', opts)) as ItemsResponse<VMCPInstance>;
	return response.items ?? [];
}
