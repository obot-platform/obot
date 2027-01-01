import { BOOTSTRAP_AUTH_PROVIDER, RECOVERY_AUTH_PROVIDER } from '$lib/constants';
import { HttpError } from '$lib/errors';
import { m } from '$lib/i18n';
import { Group } from '$lib/services/admin/types';
import { buildQueryString } from '$lib/url';
import type {
	AuthProvider,
	License,
	MCPCatalogEntry,
	MCPCatalogEntryServerManifest,
	MCPCatalogServerManifest,
	TunnelConnection,
	ServerK8sSettings,
	MCPServerOAuthCredentialRequest,
	MCPServerOAuthCredentialStatus
} from '../admin/types';
import {
	baseURL,
	doDelete,
	doGet,
	doPatch,
	doPost,
	doPut,
	handleResponse,
	type Fetcher,
	type PaginatedResponse
} from '../http';
import { AUDIT_LOG_FILTER_OPTIONS_LIMIT } from './constants';
import {
	type AppNotification,
	type AppPreferences,
	type AuditLogFilterOption,
	type AuditLogEvent,
	type AuditLogURLFilters,
	type McpAuditLogUsageFilters,
	type McpAuditLogUsageStats,
	type BootstrapStatus,
	type ClaudeConfig,
	type ClaudeEnvironment,
	type ClaudeEnvironmentPayload,
	type ClaudeOrganizationAccount,
	type ClaudeSession,
	type DefaultModelAlias,
	type DeviceCodeVerificationResponse,
	type DeviceScan,
	type DeviceScanListFilters,
	type DeviceScanResponse,
	type ImageResponse,
	type MCPResourceRequirements,
	type MCPCatalogServer,
	type MCPServerInstance,
	type MCPServerPrompt,
	type McpServerResource,
	type MCPServerTool,
	type Model,
	type OrgGroup,
	type OrgGroupPage,
	type OrgUser,
	type Profile,
	type McpServerOrInstanceAuditLogStatsFilters,
	type Version,
	type Workspace,
	type AccessControlRule,
	type AccessControlRuleManifest,
	type K8sServerDetail,
	type MCPSubField,
	type VMCP,
	type VMCPComponent,
	type VMCPInstance,
	type VMCPManifest,
	type VMCPConfiguration,
	type VMCPConfigurationPresence,
	type VMCPPreconfiguredOAuth,
	type VMCPPreconfiguredOAuthAuthorization,
	type Skill,
	type SkillStats
} from './types';

type ItemsResponse<T> = { items: T[] | null };

export async function activateInitialLocalAuthOwner(setupToken: string): Promise<void> {
	// The activation page renders setup-link failures inline, so they stay off the global toast store.
	await doPost('/local-auth/activate', { setupToken }, { dontLogErrors: true });
}

export async function exchangeRecoveryGrant(grant: string): Promise<void> {
	await doPost('/recovery/exchange', { grant }, { dontLogErrors: true });
}

export async function endRecoverySession(): Promise<void> {
	await doPost('/recovery/sign-out', {});
}

export async function changeLocalAuthPassword(password: string): Promise<void> {
	await doPost('/local-auth/change-password', { password });
}

// Shared UI actions use each resource’s own API routes.
function mcpActionPath(id: string, legacyCollection = 'mcp-servers'): string {
	return `/${id.startsWith('vmcp1') ? 'vmcps' : legacyCollection}/${id}`;
}

// Virtual MCPs

export async function listVMCPs(opts?: {
	fetch?: Fetcher;
	all?: boolean;
	minimal?: boolean;
	dontLogErrors?: boolean;
}): Promise<VMCP[]> {
	const queryParams = new URLSearchParams();
	if (opts?.all) {
		queryParams.set('all', 'true');
	}
	if (opts?.minimal) {
		queryParams.set('minimal', 'true');
	}
	const query = queryParams.toString();
	const response = (await doGet(query ? `/vmcps?${query}` : '/vmcps', {
		fetch: opts?.fetch,
		dontLogErrors: opts?.dontLogErrors
	})) as ItemsResponse<VMCP>;
	return response.items ?? [];
}

export async function getVMCP(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean; signal?: AbortSignal }
): Promise<VMCP> {
	return (await doGet(`/vmcps/${id}`, opts)) as VMCP;
}

export async function getMCPServerOrVMCP(
	id: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<MCPCatalogServer | VMCP> {
	// Resolve metadata without changing the connection used for authentication.
	if (id.startsWith('vmcpi1')) {
		const instance = await getVMCPInstance(id, opts);
		return getVMCP(instance.vmcpID, opts);
	}

	const path = id.startsWith('vmcp1') ? `/vmcps/${id}` : `/mcp-servers/${id}`;
	const parent = (await doGet(path, opts)) as MCPCatalogServer | VMCP;
	if ('vmcpID' in parent && parent.vmcpID) {
		return getVMCP(parent.vmcpID, opts);
	}

	return parent;
}

export async function createVMCP(
	manifest: VMCPManifest,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<VMCP> {
	return (await doPost('/vmcps', manifest, opts)) as VMCP;
}

export async function revealVMCP(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<VMCPConfiguration> {
	return (await doPost(`/vmcps/${id}/reveal`, {}, opts)) as VMCPConfiguration;
}

export async function getVMCPComponentConfigurationPresence(
	id: string,
	componentId: string
): Promise<VMCPConfigurationPresence> {
	return (await doGet(
		`/vmcps/${id}/components/${encodeURIComponent(componentId)}/configuration-presence`
	)) as VMCPConfigurationPresence;
}

export async function updateVMCP(
	id: string,
	manifest: VMCPManifest,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<VMCP> {
	return (await doPut(`/vmcps/${id}`, manifest, opts)) as VMCP;
}

export async function deleteVMCP(id: string, opts?: { fetch?: Fetcher }): Promise<void> {
	await doDelete(`/vmcps/${id}`, opts);
}

// The preconfigured OAuth of one remote component of a shared vMCP. Admins, owners and auditors read
// it; only admins and owners authorize and revoke it. Errors are returned to the caller, which shows
// them beside the control that failed.
function preconfiguredOAuthPath(vmcpID: string, componentID: string): string {
	return `/vmcps/${encodeURIComponent(vmcpID)}/components/${encodeURIComponent(componentID)}/preconfigured-oauth`;
}

export async function getVMCPPreconfiguredOAuth(
	vmcpID: string,
	componentID: string,
	opts?: { signal?: AbortSignal }
): Promise<VMCPPreconfiguredOAuth> {
	return (await doGet(preconfiguredOAuthPath(vmcpID, componentID), {
		...opts,
		dontLogErrors: true
	})) as VMCPPreconfiguredOAuth;
}

export async function authorizeVMCPPreconfiguredOAuth(
	vmcpID: string,
	componentID: string
): Promise<VMCPPreconfiguredOAuthAuthorization> {
	return (await doPost(
		preconfiguredOAuthPath(vmcpID, componentID),
		{},
		{ dontLogErrors: true }
	)) as VMCPPreconfiguredOAuthAuthorization;
}

export async function revokeVMCPPreconfiguredOAuth(
	vmcpID: string,
	componentID: string
): Promise<void> {
	await doDelete(preconfiguredOAuthPath(vmcpID, componentID), { dontLogErrors: true });
}

export async function triggerVMCPUpdate(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<void> {
	await doPost(`/vmcps/${id}/trigger-update`, {}, opts);
}

export async function generateVMCPComponentToolPreviews(
	vmcpID: string,
	componentID: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; config?: Record<string, string> }
): Promise<MCPCatalogEntry> {
	const response = await doPost(
		`/vmcps/${vmcpID}/components/${componentID}/generate-tool-previews`,
		opts?.config ?? {},
		{
			...opts,
			dontLogErrors: true
		}
	);
	return response as MCPCatalogEntry;
}

export async function getVMCPComponentToolPreviewsOauth(
	vmcpID: string,
	componentID: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; config?: Record<string, string> }
): Promise<string> {
	const response = (await doPost(
		`/vmcps/${vmcpID}/components/${componentID}/generate-tool-previews/oauth-url`,
		opts?.config ?? {},
		{
			...opts,
			dontLogErrors: true
		}
	)) as { oauthURL?: string };
	return response.oauthURL ?? '';
}

export async function listVMCPInstances(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<VMCPInstance[]> {
	const response = (await doGet('/vmcp-instances', opts)) as ItemsResponse<VMCPInstance>;
	return response.items ?? [];
}

export async function getVMCPInstance(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean; signal?: AbortSignal }
): Promise<VMCPInstance> {
	return (await doGet(`/vmcp-instances/${id}`, opts)) as VMCPInstance;
}

export async function createVMCPInstance(
	vmcpID: string,
	opts?: { dontLogErrors?: boolean }
): Promise<VMCPInstance> {
	return (await doPost('/vmcp-instances', { vmcpID }, opts)) as VMCPInstance;
}

export async function configureVMCPInstance(
	id: string,
	configuration: VMCPConfiguration
): Promise<VMCPInstance> {
	return (await doPost(`/vmcp-instances/${id}/configure`, configuration)) as VMCPInstance;
}

export async function revealVMCPInstance(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<VMCPConfiguration> {
	return (await doPost(`/vmcp-instances/${id}/reveal`, {}, opts)) as VMCPConfiguration;
}

export async function deleteVMCPInstance(id: string): Promise<void> {
	await doDelete(`/vmcp-instances/${id}`);
}

export async function listTunnelConnections(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<TunnelConnection[]> {
	const response = (await doGet('/tunnels', opts)) as ItemsResponse<TunnelConnection>;
	return response.items ?? [];
}

// All MCP catalog entries

export async function listMCPs(opts?: {
	fetch?: Fetcher;
	minimal?: boolean;
	dontLogErrors?: boolean;
}): Promise<MCPCatalogEntry[]> {
	const response = (await doGet(
		`/all-mcps/entries${opts?.minimal ? '?minimal=true' : ''}`,
		opts
	)) as ItemsResponse<MCPCatalogEntry>;
	return (
		response.items?.map((item) => {
			return {
				...item,
				isCatalogEntry: true
			};
		}) ?? []
	);
}

export async function getMCP(
	id: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<MCPCatalogEntry> {
	const response = (await doGet(`/all-mcps/entries/${id}`, opts)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

// All MCP catalog servers

export async function listMCPCatalogServers(opts?: {
	fetch?: Fetcher;
}): Promise<MCPCatalogServer[]> {
	const response = (await doGet('/all-mcps/servers', opts)) as {
		items: MCPCatalogServer[] | null;
	};
	return response.items ?? [];
}

export async function getMcpCatalogServer(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	return (await doGet(`/all-mcps/servers/${id}`, opts)) as MCPCatalogServer;
}

// Returns a deployment only when it appears in the current user's
// authorization-filtered server listings. Management-only visibility is not a
// connection grant and is intentionally not consulted here.
export async function getMCPTesterServer(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const [personalServers, sharedServers] = await Promise.all([
		listSingleOrRemoteMcpServers(opts),
		listMCPCatalogServers(opts)
	]);
	const server = [...personalServers, ...sharedServers].find(
		(candidate) =>
			candidate.id === id && !candidate.deleted && !candidate.template && !candidate.compositeName
	);
	if (!server) {
		throw new HttpError(404, `404 /mcp-servers/test/${id}: MCP server not found`);
	}
	return {
		...server,
		canConnect: true
	};
}

export async function listMcpCatalogServerTools(
	id: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<MCPServerTool[]> {
	try {
		return (await doGet(`${mcpActionPath(id, 'all-mcps/servers')}/tools`, {
			...opts,
			dontLogErrors: true
		})) as MCPServerTool[];
	} catch (error) {
		if (
			error instanceof Error &&
			(error.message.startsWith('424') || error.message.startsWith('412'))
		) {
			return [];
		}
		throw error;
	}
}

export async function listMcpCatalogServerPrompts(
	id: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<MCPServerPrompt[]> {
	try {
		return (await doGet(`${mcpActionPath(id, 'all-mcps/servers')}/prompts`, {
			...opts,
			dontLogErrors: true
		})) as MCPServerPrompt[];
	} catch (error) {
		if (error instanceof Error && error.message.startsWith('424')) {
			return [];
		}
		throw error;
	}
}

export async function listMcpCatalogServerResources(
	id: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<McpServerResource[]> {
	try {
		return (await doGet(`${mcpActionPath(id, 'all-mcps/servers')}/resources`, {
			...opts,
			dontLogErrors: true
		})) as McpServerResource[];
	} catch (error) {
		if (error instanceof Error && error.message.startsWith('424')) {
			return [];
		}
		throw error;
	}
}

// App preferences

export async function listAppPreferences(opts?: { fetch?: Fetcher }) {
	const response = (await doGet('/app-preferences', opts)) as AppPreferences;
	return response;
}

// Audit logs

export async function listAuditLogs(
	filters?: AuditLogURLFilters,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
) {
	const queryString = buildQueryString(filters ?? {});
	const response = (await doGet(
		`/mcp-audit-logs${queryString ? `?${queryString}` : ''}`,
		opts
	)) as PaginatedResponse<AuditLogEvent>;
	return response;
}

export async function getAuditLog(id: string | number, opts?: { fetch?: Fetcher }) {
	const response = (await doGet(`/mcp-audit-logs/detail/${id}`, opts)) as AuditLogEvent;
	return response;
}

export async function listAuditLogFilterOptions(
	filterId: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal } & Partial<AuditLogURLFilters>
) {
	const { fetch: fetchFn, signal, ...filters } = opts ?? {};
	const queryString = buildQueryString({ ...filters, limit: AUDIT_LOG_FILTER_OPTIONS_LIMIT });
	const response = (await doGet(
		`/mcp-audit-logs/filter-options/${filterId}${queryString ? `?${queryString}` : ''}`,
		{ fetch: fetchFn, signal }
	)) as {
		options: AuditLogFilterOption[];
	};
	return response;
}

export async function listMcpAuditLogUsageStats(
	filters?: Partial<McpAuditLogUsageFilters>,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
) {
	const queryString = buildQueryString(filters ?? {});
	const response = (await doGet(
		`/mcp-stats${queryString ? `?${queryString}` : ''}`,
		opts
	)) as McpAuditLogUsageStats;
	return response;
}

export async function listMcpServerOrInstanceAuditLogs(
	mcpId: string, // can either by server instance or mcp server id ex. ms- or msi-
	filters?: AuditLogURLFilters,
	opts?: { fetch?: Fetcher }
) {
	const queryString = buildQueryString(filters ?? {});
	const response = (await doGet(
		`/mcp-audit-logs/${mcpId}${queryString ? `?${queryString}` : ''}`,
		opts
	)) as PaginatedResponse<AuditLogEvent>;
	return response;
}

export async function listMcpServerOrInstanceAuditLogStats(
	mcpId: string, // can either by server instance or mcp server id ex. ms- or msi-
	filters?: McpServerOrInstanceAuditLogStatsFilters,
	opts?: { fetch?: Fetcher }
) {
	const queryString = buildQueryString(filters ?? {});
	const response = (await doGet(
		`/mcp-stats/${mcpId}${queryString ? `?${queryString}` : ''}`,
		opts
	)) as McpAuditLogUsageStats;
	return response;
}

// Auth providers

export async function listAuthProviders(opts?: { fetch?: Fetcher }): Promise<AuthProvider[]> {
	const list = (await doGet('/auth-providers', opts)) as ItemsResponse<AuthProvider>;
	if (!list.items) {
		list.items = [];
	}
	return list.items.filter((provider) => provider.configured);
}

// Bootstrap

export async function getBootstrapStatus(): Promise<BootstrapStatus> {
	return (await doGet('/bootstrap')) as BootstrapStatus;
}

// Default model aliases

export async function listDefaultModelAliases(opts?: {
	fetch?: Fetcher;
}): Promise<DefaultModelAlias[]> {
	const response = (await doGet(
		'/default-model-aliases',
		opts
	)) as ItemsResponse<DefaultModelAlias>;
	return response.items ?? [];
}

// Device login

export async function verifyDeviceCode(code: string): Promise<DeviceCodeVerificationResponse> {
	return (await doPost(
		'/token-request/verify',
		{ code },
		{ dontLogErrors: true }
	)) as DeviceCodeVerificationResponse;
}

// Device scans

export async function getDeviceScan(
	id: number | string,
	opts?: { fetch?: Fetcher }
): Promise<DeviceScan> {
	return (await doGet(`/devices/scans/${id}`, opts)) as DeviceScan;
}

export async function listDeviceScans(
	filters?: DeviceScanListFilters,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<DeviceScanResponse> {
	const queryString = buildQueryString(filters ?? {});
	return (await doGet(
		`/devices/scans${queryString ? `?${queryString}` : ''}`,
		opts
	)) as DeviceScanResponse;
}

// Images

export async function uploadImage(file: File): Promise<ImageResponse> {
	const formData = new FormData();
	formData.append('image', file);

	return (await doPost('/image/upload', formData)) as ImageResponse;
}

// MCP server instances

export async function listMcpServerInstances(opts?: {
	fetch?: Fetcher;
}): Promise<MCPServerInstance[]> {
	const response = (await doGet('/mcp-server-instances', opts)) as ItemsResponse<MCPServerInstance>;
	return response.items ?? [];
}

export async function getMcpServerInstance(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPServerInstance> {
	const response = (await doGet(`/mcp-server-instances/${id}`, opts)) as MCPServerInstance;
	return response;
}

export async function createMcpServerInstance(mcpServerID: string): Promise<MCPServerInstance> {
	const response = (await doPost('/mcp-server-instances', {
		mcpServerID
	})) as MCPServerInstance;
	return response;
}

export async function configureMcpServerInstance(
	id: string,
	envs: Record<string, string>
): Promise<MCPServerInstance> {
	const response = (await doPost(
		`/mcp-server-instances/${id}/configure`,
		envs
	)) as MCPServerInstance;
	return response;
}

export async function revealMcpServerInstance(
	id: string,
	opts?: { dontLogErrors?: boolean }
): Promise<Record<string, string>> {
	const response = (await doPost(`/mcp-server-instances/${id}/reveal`, {}, opts)) as Record<
		string,
		string
	> | null;
	return response ?? {};
}

export async function deleteMcpServerInstance(id: string): Promise<void> {
	await doDelete(`/mcp-server-instances/${id}`);
}

// MCP servers

export async function listSingleOrRemoteMcpServers(opts?: {
	fetch?: Fetcher;
}): Promise<MCPCatalogServer[]> {
	const response = (await doGet('/mcp-servers', opts)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

export async function getSingleOrRemoteMcpServer(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doGet(`/mcp-servers/${id}`, opts)) as MCPCatalogServer;
	return response;
}

export async function createSingleOrRemoteMcpServer(server: {
	catalogEntryID?: string;
	manifest?: {
		remoteConfig?: {
			url?: string;
		};
	};
	alias?: string;
}): Promise<MCPCatalogServer> {
	const response = (await doPost('/mcp-servers', server)) as MCPCatalogServer;
	return response;
}

export async function updateSingleOrRemoteMcpServerAlias(id: string, alias: string): Promise<void> {
	await doPut(`/mcp-servers/${id}/alias`, { alias });
}

export async function updateRemoteMcpServerUrl(id: string, url: string): Promise<void> {
	await doPost(`/mcp-servers/${id}/update-url`, { url });
}

export async function updateMcpServerManifest(
	id: string,
	manifest: MCPCatalogServerManifest
): Promise<MCPCatalogServer> {
	const response = (await doPut(`/mcp-servers/${id}`, manifest)) as MCPCatalogServer;
	return response;
}

export async function deleteSingleOrRemoteMcpServer(id: string): Promise<void> {
	await doDelete(`/mcp-servers/${id}`);
}

export async function configureSingleOrRemoteMcpServer(
	id: string,
	envs: Record<string, string>
): Promise<MCPCatalogServer> {
	const response = (await doPost(`/mcp-servers/${id}/configure`, envs)) as MCPCatalogServer;
	return response;
}

export async function deconfigureSingleOrRemoteMcpServer(id: string): Promise<void> {
	await doPost(`/mcp-servers/${id}/deconfigure`, {});
}

export async function revealSingleOrRemoteMcpServer(
	id: string,
	opts?: { dontLogErrors?: boolean }
): Promise<Record<string, string>> {
	return doPost(`/mcp-servers/${id}/reveal`, {}, opts) as Promise<Record<string, string>>;
}

export async function clearMcpServerOAuth(
	id: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`${mcpActionPath(id)}/oauth`, opts);
}

export async function clearVMCPComponentOAuth(
	vmcpID: string,
	componentID: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/vmcps/${vmcpID}/components/${componentID}/oauth`, opts);
}

// Lists the IDs of the vMCP components the current user has authenticated with OAuth.
export async function getVMCPOAuthStatus(
	vmcpID: string,
	opts?: { signal?: AbortSignal; dontLogErrors?: boolean }
): Promise<string[]> {
	const response = (await doGet(`/vmcps/${vmcpID}/oauth-status`, opts)) as {
		authenticatedComponents?: string[];
	};
	return response.authenticatedComponents ?? [];
}

// 412 means oauth is needed
export async function getMcpServerOauthURL(
	id: string,
	opts?: { signal?: AbortSignal }
): Promise<string> {
	try {
		const response = (await doGet(`${mcpActionPath(id)}/oauth-url`, {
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

export async function restartMcpServer(id: string, opts?: { fetch?: Fetcher }): Promise<void> {
	await doPost(`/mcp-servers/${id}/restart`, {}, opts);
}

export async function restartK8sDeployment(mcpServerId: string, opts?: { fetch?: Fetcher }) {
	await doPost(`/mcp-servers/${mcpServerId}/restart`, {}, opts);
}

export async function validateSingleOrRemoteMcpServerLaunched(mcpServerId: string): Promise<{
	success: boolean;
	message?: string;
	code?: number;
}> {
	try {
		await doPost(`${mcpActionPath(mcpServerId)}/launch`, {}, { dontLogErrors: true });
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

export async function listSingleOrRemoteMcpServerLogs(mcpServerId: string): Promise<string[]> {
	const response = (await doGet(`/mcp-servers/${mcpServerId}/logs`, {
		dontLogErrors: true
	})) as ItemsResponse<string>;
	return response.items ?? [];
}

export async function listSingleOrRemoteMcpServerPrompts(id: string): Promise<MCPServerPrompt[]> {
	try {
		const response = (await doGet(`${mcpActionPath(id)}/prompts`, {
			dontLogErrors: true
		})) as ItemsResponse<MCPServerPrompt>;
		return response.items ?? [];
	} catch (error) {
		if (error instanceof Error && error.message.startsWith('424')) {
			return [];
		}
		throw error;
	}
}

export async function listSingleOrRemoteMcpServerResources(
	id: string
): Promise<McpServerResource[]> {
	try {
		const response = (await doGet(`${mcpActionPath(id)}/resources`, {
			dontLogErrors: true
		})) as ItemsResponse<McpServerResource>;
		return response.items ?? [];
	} catch (error) {
		if (error instanceof Error && error.message.startsWith('424')) {
			return [];
		}
		throw error;
	}
}

// Models

export async function listModels(opts?: { fetch?: Fetcher }): Promise<Model[]> {
	const response = (await doGet('/models', opts)) as ItemsResponse<Model>;
	return response.items ?? [];
}

// Organization

/**
 * Fetches one page of the auth provider's groups.
 *
 * A directory can hold tens of thousands of groups, so callers must page rather than expect the
 * whole collection. Paging is by opaque cursor, forwarded to the identity provider, so there is no
 * total and no way to jump to an arbitrary page. Use `resolveGroups` instead when you already know
 * which group IDs you need.
 */
export async function listGroups(opts?: {
	fetch?: Fetcher;
	query?: string;
	limit?: number;
	cursor?: string;
	signal?: AbortSignal;
}): Promise<OrgGroupPage> {
	const queryString = buildQueryString({
		name: opts?.query,
		limit: opts?.limit,
		cursor: opts?.cursor
	});
	const response = (await doGet(
		`/groups${queryString ? `?${queryString}` : ''}`,
		opts
	)) as OrgGroupPage;

	return {
		items: response?.items ?? [],
		nextCursor: response?.nextCursor || undefined,
		source: response?.source ?? 'provider',
		degraded: response?.degraded ?? false,
		reset: response?.reset ?? false
	};
}

const RESOLVE_GROUPS_CHUNK_SIZE = 100;
const RESOLVE_GROUPS_MAX_CONCURRENCY = 4;

/**
 * Resolves specific group IDs to their display names.
 *
 * Larger inputs are split across several requests and recombined, so a caller never has to think
 * about the batch limit. IDs that cannot be resolved come back named after themselves.
 */
export async function resolveGroups(
	ids: string[],
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<OrgGroup[]> {
	if (ids.length === 0) return [];

	const batches: string[][] = [];
	for (let i = 0; i < ids.length; i += RESOLVE_GROUPS_CHUNK_SIZE) {
		batches.push(ids.slice(i, i + RESOLVE_GROUPS_CHUNK_SIZE));
	}

	// Indexed rather than appended, so the result stays in the order the IDs were asked for however
	// the requests interleave.
	const pages: OrgGroupPage[] = new Array(batches.length);
	let next = 0;

	async function worker() {
		while (next < batches.length) {
			const index = next++;
			pages[index] = (await doGet(
				`/groups?${buildQueryString({ ids: batches[index] })}`,
				opts
			)) as OrgGroupPage;
		}
	}

	await Promise.all(
		Array.from({ length: Math.min(RESOLVE_GROUPS_MAX_CONCURRENCY, batches.length) }, () => worker())
	);

	return pages.flatMap((page) => page?.items ?? []);
}

export async function listUsers(opts?: {
	fetch?: Fetcher;
	signal?: AbortSignal;
	dontLogErrors?: boolean;
}): Promise<OrgUser[]> {
	const response = (await doGet('/users', opts)) as ItemsResponse<OrgUser>;
	return response.items ?? [];
}

export async function listUsersIncludeDeleted(opts?: {
	fetch?: Fetcher;
	signal?: AbortSignal;
}): Promise<OrgUser[]> {
	const response = (await doGet('/users?includeDeleted=true', opts)) as ItemsResponse<OrgUser>;
	return response.items ?? [];
}

// Profile

export async function getProfile(opts?: { fetch?: Fetcher }): Promise<Profile> {
	const obj = (await doGet('/me', opts)) as Profile;
	obj.isAdmin = () => {
		return obj.groups.includes(Group.ADMIN);
	};
	obj.hasAdminAccess = () => {
		return obj.groups.includes(Group.ADMIN_READONLY) || obj.groups.includes(Group.AUDITOR);
	};
	obj.isAdminReadonly = () => {
		return !obj.groups.includes(Group.ADMIN) && !!obj.hasAdminAccess?.();
	};
	obj.isOwner = () => {
		return obj.groups.includes(Group.OWNER);
	};
	obj.isBootstrapUser = () => {
		return obj.currentAuthProvider === BOOTSTRAP_AUTH_PROVIDER;
	};
	obj.isRecoveryUser = () => {
		return obj.currentAuthProvider === RECOVERY_AUTH_PROVIDER;
	};
	obj.loaded = true;
	return obj;
}

export async function patchProfile(
	profile: Partial<Profile>,
	opts?: { dontLogErrors?: boolean }
): Promise<Profile> {
	return (await doPatch('/me', profile, opts)) as Profile;
}

export async function deleteProfile() {
	return doDelete(`/me`);
}

// Users

export async function getUser(
	userID: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<OrgUser> {
	const response = (await doGet(`/users/${userID}`, opts)) as OrgUser;
	return response;
}

// Version

export async function getVersion(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<Version> {
	const version = (await doGet('/version', opts)) as Version;
	return version;
}

export async function getAppNotification(opts?: { fetch?: Fetcher }): Promise<AppNotification> {
	return (await doGet('/app-notification', opts)) as AppNotification;
}

export async function getK8sResourceDefaults(opts?: {
	fetch?: Fetcher;
	signal?: AbortSignal;
	dontLogErrors?: boolean;
}): Promise<MCPResourceRequirements> {
	return (await doGet('/default-k8s-settings', opts)) as MCPResourceRequirements;
}

// Workspace access control rules

export async function listWorkspaceAccessControlRules(
	workspaceID: string,
	opts?: {
		fetch?: Fetcher;
	}
): Promise<AccessControlRule[]> {
	const response = (await doGet(
		`/workspaces/${workspaceID}/access-control-rules`,
		opts
	)) as ItemsResponse<AccessControlRule>;
	return response.items ?? [];
}

export async function getWorkspaceAccessControlRule(
	workspaceID: string,
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<AccessControlRule> {
	const response = (await doGet(
		`/workspaces/${workspaceID}/access-control-rules/${id}`,
		opts
	)) as AccessControlRule;
	return response;
}

export async function createWorkspaceAccessControlRule(
	workspaceID: string,
	rule: AccessControlRuleManifest
): Promise<AccessControlRule> {
	const response = (await doPost(
		`/workspaces/${workspaceID}/access-control-rules`,
		rule
	)) as AccessControlRule;
	return response;
}

export async function updateWorkspaceAccessControlRule(
	workspaceID: string,
	id: string,
	rule: AccessControlRuleManifest
): Promise<AccessControlRule> {
	return (await doPut(
		`/workspaces/${workspaceID}/access-control-rules/${id}`,
		rule
	)) as AccessControlRule;
}

export async function deleteWorkspaceAccessControlRule(
	workspaceID: string,
	id: string
): Promise<void> {
	await doDelete(`/workspaces/${workspaceID}/access-control-rules/${id}`);
}

// Workspace MCP catalog entries

export async function listWorkspaceMCPCatalogEntries(
	workspaceID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogEntry[]> {
	const response = (await doGet(
		`/workspaces/${workspaceID}/entries`,
		opts
	)) as ItemsResponse<MCPCatalogEntry>;
	return (
		response.items?.map((item) => {
			return {
				...item,
				isCatalogEntry: true
			};
		}) ?? []
	);
}

export async function getWorkspaceMCPCatalogEntry(
	workspaceID: string,
	entryID: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<MCPCatalogEntry> {
	const response = (await doGet(
		`/workspaces/${workspaceID}/entries/${entryID}`,
		opts
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function createWorkspaceMCPCatalogEntry(
	workspaceID: string,
	entry: MCPCatalogEntryServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogEntry> {
	const response = (await doPost(
		`/workspaces/${workspaceID}/entries`,
		entry,
		opts
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function revealWorkspaceMCPCatalogEntry(
	workspaceID: string,
	entryID: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<Record<string, string>> {
	return (await doPost(`/workspaces/${workspaceID}/entries/${entryID}/reveal`, {}, opts)) as Record<
		string,
		string
	>;
}

export async function updateWorkspaceMCPCatalogEntry(
	workspaceID: string,
	entryID: string,
	entry: MCPCatalogEntryServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogEntry> {
	const response = (await doPut(
		`/workspaces/${workspaceID}/entries/${entryID}`,
		entry,
		opts
	)) as MCPCatalogEntry;
	return {
		...response,
		isCatalogEntry: true
	};
}

export async function deleteWorkspaceMCPCatalogEntry(
	workspaceID: string,
	entryID: string
): Promise<void> {
	await doDelete(`/workspaces/${workspaceID}/entries/${entryID}`);
}

export async function getWorkspaceMCPCatalogEntryOAuthCredentials(
	workspaceID: string,
	entryID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPServerOAuthCredentialStatus> {
	const response = (await doGet(`/workspaces/${workspaceID}/entries/${entryID}/oauth-credentials`, {
		...opts,
		dontLogErrors: true
	})) as MCPServerOAuthCredentialStatus;
	return response;
}

export async function setWorkspaceMCPCatalogEntryOAuthCredentials(
	workspaceID: string,
	entryID: string,
	credentials: MCPServerOAuthCredentialRequest,
	opts?: { fetch?: Fetcher }
): Promise<MCPServerOAuthCredentialStatus> {
	const response = (await doPost(
		`/workspaces/${workspaceID}/entries/${entryID}/oauth-credentials`,
		credentials,
		opts
	)) as MCPServerOAuthCredentialStatus;
	return response;
}

export async function deleteWorkspaceMCPCatalogEntryOAuthCredentials(
	workspaceID: string,
	entryID: string,
	opts?: { signal?: AbortSignal }
): Promise<void> {
	await doDelete(`/workspaces/${workspaceID}/entries/${entryID}/oauth-credentials`, opts);
}

export async function generateWorkspaceMCPCatalogEntryToolPreviews(
	workspaceID: string,
	entryID: string,
	body?: {
		config?: Record<string, string>;
		url?: string;
	},
	opts?: { fetch?: Fetcher; dryRun?: boolean }
): Promise<MCPCatalogEntry> {
	const path = `/workspaces/${workspaceID}/entries/${entryID}/generate-tool-previews`;
	const url = opts?.dryRun ? `${path}?dryRun=true` : path;
	const resp = await doPost(url, body ?? {}, {
		...opts,
		dontLogErrors: true
	});
	return resp as MCPCatalogEntry;
}

export async function getWorkspaceMCPCatalogEntryToolPreviewsOauth(
	workspaceID: string,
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
	opts?: { fetch?: Fetcher }
): Promise<string | Record<string, string>> {
	try {
		const response = (await doPost(
			`/workspaces/${workspaceID}/entries/${entryID}/generate-tool-previews/oauth-url`,
			body ?? {},
			{
				...opts,
				dontLogErrors: true
			}
		)) as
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

export async function listWorkspaceMCPServersForEntry(
	workspaceID: string,
	entryID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer[]> {
	const response = (await doGet(
		`/workspaces/${workspaceID}/entries/${entryID}/servers`,
		opts
	)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

export async function getWorkspaceCatalogEntryServer(
	workspaceID: string,
	entryID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	const response = (await doGet(
		`/workspaces/${workspaceID}/entries/${entryID}/servers/${mcpServerId}`,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function getWorkspaceCatalogEntryServerK8sDetails(
	workspaceID: string,
	entryID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
) {
	const response = (await doGet(
		`/workspaces/${workspaceID}/entries/${entryID}/servers/${mcpServerId}/details`,
		opts
	)) as K8sServerDetail;
	return response;
}

// Composite MCP OAuth helpers
export type PendingCompositeAuth = {
	catalogEntryID?: string;
	componentID?: string;
	mcpServerID: string;
	name?: string;
	icon?: string;
	authURL: string;
};

export async function checkCompositeOAuth(
	compositeMcpId: string,
	opts?: { oauthAuthRequestID?: string; signal?: AbortSignal }
): Promise<PendingCompositeAuth[]> {
	let url = `/oauth/vmcp/${compositeMcpId}`;
	if (opts?.oauthAuthRequestID) {
		url += `?oauth_auth_request=${opts.oauthAuthRequestID}`;
	}
	const response = await doGet(url, { signal: opts?.signal, dontLogErrors: true });

	return Array.isArray(response) ? response : [];
}

export async function checkCompositeOAuthComponent(
	compositeMcpId: string,
	componentMcpId: string,
	opts?: { oauthAuthRequestID?: string; signal?: AbortSignal }
): Promise<{ authURL?: string }> {
	let url = `/oauth/vmcp/${encodeURIComponent(compositeMcpId)}/components/${encodeURIComponent(componentMcpId)}`;
	if (opts?.oauthAuthRequestID) {
		url += `?oauth_auth_request=${encodeURIComponent(opts.oauthAuthRequestID)}`;
	}
	return (await doGet(url, { signal: opts?.signal, dontLogErrors: true })) as { authURL?: string };
}

export type OAuthConsent = {
	authRequestID: string;
	continueURL: string;
	cancelURL: string;
	clientName: string;
	clientCredentialSource:
		| 'client_id_metadata_document'
		| 'dynamic_client'
		| 'static_client_credentials';
	clientURI?: string;
	redirectURI: string;
	scope?: string;
	policyURI?: string;
	tosURI?: string;
	mcpConfigRequired: boolean;
	mcpServer?: MCPCatalogServer;
	mcpServerInstance?: MCPServerInstance;
	vmcpInstanceID?: string;
	vmcpComponents?: VMCPComponent[];
	mcpAuthRequired: boolean;
	userHasSecondLevelOAuthed: boolean;
	mcpServerName?: string;
	mcpServerURL?: string;
	thirdPartyAuthURL?: string;
};

function oauthRootURL() {
	return baseURL.replace(/\/api$/, '');
}

export async function getOAuthConsent(
	authRequestID: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal; dontLogErrors?: boolean }
): Promise<OAuthConsent> {
	const path = `/oauth/consent/${authRequestID}`;
	const f = opts?.fetch || fetch;
	const response = await f(oauthRootURL() + path, {
		signal: opts?.signal
	});
	return (await handleResponse(response, path, opts)) as OAuthConsent;
}

export async function getWorkspaceCatalogEntryServerK8sSettingsStatus(
	workspaceID: string,
	entryID: string,
	mcpServerId: string,
	opts?: { dontLogErrors?: boolean }
) {
	const response = (await doGet(
		`/workspaces/${workspaceID}/entries/${entryID}/servers/${mcpServerId}/k8s-settings-status`,
		opts
	)) as ServerK8sSettings;
	return response;
}

export async function restartWorkspaceCatalogEntryServerDeployment(
	workspaceID: string,
	entryID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	await doPost(
		`/workspaces/${workspaceID}/entries/${entryID}/servers/${mcpServerId}/restart`,
		{},
		opts
	);
}

export async function redeployWorkspaceCatalogEntryServerWithK8sSettings(
	workspaceID: string,
	entryID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	const response = await doPost(
		`/workspaces/${workspaceID}/entries/${entryID}/servers/${mcpServerId}/redeploy-with-k8s-settings`,
		{},
		opts
	);
	return response;
}

// Workspace MCP catalog servers

export async function listWorkspaceMCPCatalogServers(
	workspaceID: string,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer[]> {
	const response = (await doGet(
		`/workspaces/${workspaceID}/servers`,
		opts
	)) as ItemsResponse<MCPCatalogServer>;
	return response.items ?? [];
}

export async function getWorkspaceMCPCatalogServer(
	workspaceID: string,
	serverID: string,
	opts?: { fetch?: Fetcher; signal?: AbortSignal }
): Promise<MCPCatalogServer> {
	const response = (await doGet(
		`/workspaces/${workspaceID}/servers/${serverID}`,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function createWorkspaceMCPCatalogServer(
	workspaceID: string,
	server: MCPCatalogServerManifest,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPost(
		`/workspaces/${workspaceID}/servers`,
		server,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function deployWorkspaceMultiUserCatalogEntry(
	workspaceID: string,
	catalogEntryID: string,
	server?: {
		manifest?: { config?: (MCPSubField & { usage: string })[]; remoteConfig?: { url?: string } };
		alias?: string;
	},
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPost(
		`/workspaces/${workspaceID}/servers`,
		{ ...server, catalogEntryID },
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function updateWorkspaceMCPCatalogServer(
	workspaceID: string,
	serverID: string,
	server: MCPCatalogServerManifest['manifest'],
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPut(
		`/workspaces/${workspaceID}/servers/${serverID}`,
		server,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function deleteWorkspaceMCPCatalogServer(
	workspaceID: string,
	serverID: string
): Promise<void> {
	await doDelete(`/workspaces/${workspaceID}/servers/${serverID}`, {});
}

export async function configureWorkspaceMCPCatalogServer(
	workspaceID: string,
	serverID: string,
	envs: Record<string, string>,
	opts?: { fetch?: Fetcher }
): Promise<MCPCatalogServer> {
	const response = (await doPost(
		`/workspaces/${workspaceID}/servers/${serverID}/configure`,
		envs,
		opts
	)) as MCPCatalogServer;
	return response;
}

export async function updateWorkspaceMCPCatalogServerAlias(
	workspaceID: string,
	serverID: string,
	alias: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPut(`/workspaces/${workspaceID}/servers/${serverID}/alias`, { alias }, opts);
}

export async function revealWorkspaceMCPCatalogServer(
	workspaceID: string,
	serverID: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<Record<string, string>> {
	const response = (await doPost(
		`/workspaces/${workspaceID}/servers/${serverID}/reveal`,
		{},
		{
			...opts,
			dontLogErrors: true
		}
	)) as Record<string, string>;
	return response;
}

export async function listWorkspaceMcpCatalogServerInstances(
	workspaceID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	const response = (await doGet(
		`/workspaces/${workspaceID}/servers/${mcpServerId}/instances`,
		opts
	)) as ItemsResponse<MCPServerInstance>;
	return response.items ?? [];
}

// 412 means oauth is needed
export async function getWorkspaceMcpServerOauthURL(
	workspaceID: string,
	id: string,
	opts?: { signal?: AbortSignal }
): Promise<string> {
	try {
		const response = (await doGet(`/workspaces/${workspaceID}/servers/${id}/oauth-url`, {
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

export async function getWorkspaceK8sServerDetail(
	workspaceID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
) {
	const response = (await doGet(
		`/workspaces/${workspaceID}/servers/${mcpServerId}/details`,
		opts
	)) as K8sServerDetail;
	return response;
}

export async function getWorkspaceK8sServerStatus(
	workspaceID: string,
	mcpServerId: string,
	opts?: { dontLogErrors?: boolean }
) {
	const response = (await doGet(
		`/workspaces/${workspaceID}/servers/${mcpServerId}/k8s-settings-status`,
		opts
	)) as ServerK8sSettings;
	return response;
}

export async function restartWorkspaceK8sServerDeployment(
	workspaceID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	await doPost(`/workspaces/${workspaceID}/servers/${mcpServerId}/restart`, {}, opts);
}

export async function redeployWorkspaceK8sServerWithK8sSettings(
	workspaceID: string,
	mcpServerId: string,
	opts?: { fetch?: Fetcher }
) {
	const response = await doPost(
		`/workspaces/${workspaceID}/servers/${mcpServerId}/redeploy-with-k8s-settings`,
		{},
		opts
	);
	return response;
}

// Workspaces

export async function listWorkspaces(opts?: { fetch?: Fetcher }): Promise<Workspace[]> {
	const response = (await doGet('/workspaces', opts)) as ItemsResponse<Workspace>;
	return response.items ?? [];
}

export async function fetchWorkspaceIDForProfile(
	profileID?: string,
	opts?: { fetch?: Fetcher }
): Promise<string> {
	const currentProfileID = profileID ? profileID : (await getProfile(opts)).id;
	const workspaces = await listWorkspaces(opts);
	const workspaceID = workspaces.find((w) => w.userID === currentProfileID)?.id ?? null;
	if (!workspaceID) {
		throw new HttpError(404, m.core_workspace_not_found());
	}
	return workspaceID;
}

// License

export async function getLicense(opts?: { fetch?: Fetcher }): Promise<License> {
	return (await doGet('/license', opts)) as License;
}

// Skills

export async function listSkills(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<Skill[]> {
	const response = (await doGet('/skills', opts)) as ItemsResponse<Skill>;
	return response.items ?? [];
}

export async function getSkillStats(opts?: {
	all?: boolean;
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<SkillStats> {
	return (await doGet(`/skill-stats${opts?.all ? '?all=true' : ''}`, opts)) as SkillStats;
}

export async function getSkill(id: string, opts?: { fetch?: Fetcher }): Promise<Skill> {
	return (await doGet(`/skills/${encodeURIComponent(id)}`, opts)) as Skill;
}

export async function downloadSkill(
	id: string,
	opts?: { fetch?: Fetcher; dontLogErrors?: boolean }
): Promise<Blob> {
	return (await doGet(`/skills/${encodeURIComponent(id)}/download`, {
		...opts,
		blob: true
	})) as Blob;
}

// Claude

export async function getClaudeConfig(opts?: {
	fetch?: Fetcher;
	dontLogErrors?: boolean;
}): Promise<ClaudeConfig> {
	return (await doGet('/claude-environments', opts)) as ClaudeConfig;
}

export async function createClaudeEnvironment(
	environment: ClaudeEnvironmentPayload,
	opts?: { fetch?: Fetcher }
): Promise<ClaudeEnvironment> {
	return (await doPost('/claude-environments', environment, opts)) as ClaudeEnvironment;
}

export async function updateClaudeEnvironment(
	id: string,
	environment: ClaudeEnvironmentPayload,
	opts?: { fetch?: Fetcher }
): Promise<ClaudeEnvironment> {
	return (await doPut(`/claude-environments/${id}`, environment, opts)) as ClaudeEnvironment;
}

export async function deleteClaudeEnvironment(
	id: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doDelete(`/claude-environments/${id}`, opts);
}

export async function updateClaudeEnvironmentTag(
	id: string,
	enabled: boolean,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPut(`/claude-environments/${id}/claude-tag`, { enabled }, opts);
}

export async function listClaudeSessions(opts?: {
	all?: boolean;
	dontLogErrors?: boolean;
	fetch?: Fetcher;
}): Promise<ClaudeSession[]> {
	const response = (await doGet(opts?.all ? '/claude-sessions?all=true' : '/claude-sessions', {
		dontLogErrors: opts?.dontLogErrors,
		fetch: opts?.fetch
	})) as ItemsResponse<ClaudeSession>;
	return response.items ?? [];
}

export async function suspendClaudeSession(
	name: string,
	opts?: { fetch?: Fetcher }
): Promise<void> {
	await doPost(`/claude-sessions/${encodeURIComponent(name)}/suspend`, {}, opts);
}

export async function deleteClaudeSession(name: string, opts?: { fetch?: Fetcher }): Promise<void> {
	await doDelete(`/claude-sessions/${encodeURIComponent(name)}`, opts);
}

export async function listClaudeOrganizationAccounts(
	organization: string,
	opts?: { fetch?: Fetcher }
): Promise<ClaudeOrganizationAccount[]> {
	const response = (await doGet(
		`/claude-organizations/${encodeURIComponent(organization)}/accounts`,
		opts
	)) as ItemsResponse<ClaudeOrganizationAccount>;
	return response.items ?? [];
}

export async function updateClaudeOrganizationAccounts(
	organization: string,
	items: ClaudeOrganizationAccount[],
	opts?: { fetch?: Fetcher }
): Promise<ClaudeOrganizationAccount[]> {
	const response = (await doPut(
		`/claude-organizations/${encodeURIComponent(organization)}/accounts`,
		{ items },
		opts
	)) as ItemsResponse<ClaudeOrganizationAccount>;
	return response.items ?? [];
}
