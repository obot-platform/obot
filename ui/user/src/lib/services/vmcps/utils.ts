import type { ReadonlyURL } from '$app/state';
import { DEFAULT_MCP_CATALOG_ID } from '$lib/constants';
import { m } from '$lib/i18n';
import type {
	MCPCatalogEntry,
	MCPCatalogServer,
	VMCPComponent,
	VMCPComponentStatus,
	MCPConfig,
	OrgUser,
	VMCP,
	VMCPInstance,
	VMCPManifest
} from '$lib/services';
import { profile } from '$lib/stores';
import { goto, replaceState } from '$lib/url';
import { getUserDisplayName } from '$lib/utils';
import { AiClient } from '../user/constants';
import { getLocalhostCallbackPaths, getManifestConfiguration } from '../user/mcp';
import {
	COMPONENT_LABEL_SEPARATOR,
	MCP_SERVER_POPULARITY_ORDER,
	WIRE_MAX_ARCH_PX,
	WIRE_SEGMENTS
} from './constants';
import type {
	Point,
	RectLike,
	VMcpComponentView,
	VMcpFilterContext,
	VMcpFilterOption,
	VMcpFilters,
	VMcpSortBy,
	VMcpSortDirection,
	VMcpStatusFilter
} from './types';

export function joinComponentLabels(parts: Array<string | undefined>) {
	return parts
		.map((part) => part?.trim() ?? '')
		.filter(Boolean)
		.join(COMPONENT_LABEL_SEPARATOR);
}

export function isJoinedComponentLabel(
	current: string | undefined,
	parts: Array<string | undefined>,
	maxLength?: number
) {
	const joined = joinComponentLabels(parts);
	if (!joined) return false;
	const expected = maxLength ? joined.slice(0, maxLength) : joined;
	const value = (current ?? '').trim();
	return value === expected || value === joined;
}

export function appendComponentLabel(
	current: string | undefined,
	existingParts: Array<string | undefined>,
	added: string | undefined,
	maxLength?: number
) {
	if (!added?.trim()) return current;
	if (!isJoinedComponentLabel(current, existingParts, maxLength)) return current;
	const next = joinComponentLabels([...existingParts, added]);
	return maxLength ? next.slice(0, maxLength) : next;
}

export type VMcpFormData = {
	displayName: string;
	description: string;
	toolSearch: boolean;
};

export const initVMcp = (): VMcpFormData => ({
	displayName: '',
	description: '',
	toolSearch: false
});

// Catalog-synced vMCPs are managed by their source catalog and cannot be
// updated or deleted through the API.
export function isCatalogSyncedVMcp(vmcp?: VMCP) {
	return Boolean(vmcp?.sourceURL);
}

export function vmcpNeedsUpdate(vmcp: VMCP) {
	return vmcp.status?.components?.some((component) => component.needsUpdate) ?? false;
}

// Whether a component's catalog entry is missing, so the vMCP refuses connections.
export function vmcpHasMissingCatalogEntry(vmcp: VMCP): boolean {
	return vmcp.status?.components?.some((component) => component.sourceMissing) ?? false;
}

// Whether a component is behind its catalog entry, or its entry is missing, which only catalog
// sync can resolve for a catalog-synced vMCP. A component whose connections only hold older
// snapshots is current, and updating the vMCP releases those.
export function vmcpNeedsCatalogSync(vmcp: VMCP): boolean {
	return (
		vmcp.status?.components?.some(
			(component) =>
				component.sourceMissing || (component.needsUpdate && !component.connectionSnapshot)
		) ?? false
	);
}

// mcpServerHostedUnavailable reports whether entry needs a hosted server that the runtime backend engine cannot run:
// the "none" backend runs no workloads.
export function mcpServerHostedUnavailable(
	entry: MCPCatalogEntry,
	engine: string | undefined
): boolean {
	return engine === 'none' && !['remote', 'vmcp', 'builtin'].includes(entry.manifest.runtime);
}

export function mcpServerNeedsStaticOAuthConfiguration(entry: MCPCatalogEntry): boolean {
	return Boolean(
		entry.manifest.runtime === 'remote' &&
		entry.manifest.remoteConfig?.staticOAuthRequired &&
		!entry.oauthCredentialConfigured
	);
}

export function vmcpMissingStaticOAuthComponent(vmcp: VMCP): VMCPComponent | undefined {
	return vmcp.components?.find(
		(component) =>
			component.catalogEntry?.manifest?.remoteConfig?.staticOAuthRequired &&
			vmcp.status?.components?.some(
				(status) =>
					status.name === component.name &&
					status.error === 'static OAuth credentials are not configured'
			)
	);
}

export function vmcpNeedsAdminConfiguration(vmcp: VMCP): boolean {
	return Boolean(
		vmcpMissingStaticOAuthComponent(vmcp) ||
		vmcp.status?.components?.some((status) =>
			status.error?.startsWith('missing required administrator configuration:')
		)
	);
}

export const VMCP_COMPONENT_URL_KEY = '__url';

/**
 * A remote component constrained to a hostname, with no fixed URL, needs each connection
 * to supply its URL. The backend adds this as a required, user-allowed `__url` value per
 * connection (ComponentsForInstance in pkg/vmcp/legacy.go), but vMCP responses carry the
 * components without it, so add it here wherever the user's connection is configured.
 */
export function vmcpComponentForConnection(component: VMCPComponent): VMCPComponent {
	const manifest = component.catalogEntry?.manifest;
	const remote = manifest?.remoteConfig;
	if (!manifest || !remote || remote.fixedURL || !remote.hostname) return component;

	const config = manifest.config ?? [];
	const configuration = component.configuration ?? [];
	const urlField: MCPConfig = {
		key: VMCP_COMPONENT_URL_KEY,
		name: m.vmcps_server_url(),
		description: m.vmcps_url_must_have_hostname({ hostname: remote.hostname }),
		usage: 'interpolated',
		required: true,
		sensitive: false,
		value: ''
	};
	return {
		...component,
		catalogEntry: {
			...component.catalogEntry,
			manifest: {
				...manifest,
				config: config.some((field) => field.key === VMCP_COMPONENT_URL_KEY)
					? config
					: [...config, urlField]
			}
		},
		configuration: configuration.some((policy) => policy.key === VMCP_COMPONENT_URL_KEY)
			? configuration
			: [...configuration, { key: VMCP_COMPONENT_URL_KEY, policy: 'userAllowed' }]
	};
}

/** The vMCP's components with every value the user's connection must supply. */
export function vmcpComponentsForConnection(vmcp: VMCP): VMCPComponent[] {
	const urlComponents = vmcp.connectionURLComponents;
	// The backend lists the components that need a URL from the user's effective snapshots: a
	// migrated connection may retain a fixed URL, and components it disabled are omitted.
	return (vmcp.components ?? []).map((component) =>
		!urlComponents || (component.id && urlComponents.includes(component.id))
			? vmcpComponentForConnection(component)
			: component
	);
}

export function vmcpHasUserAllowedConfiguration(vmcp: VMCP) {
	return vmcpComponentsForConnection(vmcp).some((component) =>
		component.configuration?.some((field) => field.policy === 'userAllowed')
	);
}

export function vmcpInstanceNeedsUserConfiguration(instance?: VMCPInstance) {
	return Boolean(instance?.status?.missingRequiredConfiguration?.length);
}

export function vmcpUserInstances(
	vmcp: VMCP,
	instances: VMCPInstance[],
	userId: string
): VMCPInstance[] {
	return instances.filter(
		(instance) => instance.vmcpID === vmcp.id && instance.userID === userId && !instance.deleted
	);
}

export function vmcpMatchesStatusFilter(
	vmcp: VMCP,
	status: VMcpStatusFilter,
	instances: VMCPInstance[],
	userId: string
): boolean {
	const myInstances = vmcpUserInstances(vmcp, instances, userId);
	switch (status) {
		case 'needs-update':
			return vmcpNeedsUpdate(vmcp);
		case 'not-configured':
			return myInstances.some((instance) => vmcpInstanceNeedsUserConfiguration(instance));
		case 'connected':
			return myInstances.length > 0;
		case 'not-connected':
			return myInstances.length === 0;
	}
}

export function vmcpOutdatedComponents(vmcp: VMCP): VMCPComponent[] {
	const statuses = vmcp.status?.components ?? [];
	return (vmcp.components ?? []).filter((component) =>
		statuses.some((status) => status.name === component.name && status.needsUpdate)
	);
}

export function vmcpComponentStatus(
	vmcp: VMCP,
	component: VMCPComponent
): VMCPComponentStatus | undefined {
	return vmcp.status?.components?.find((status) => status.name === component.name);
}

export function vmcpUpdateConfigurationTargets(
	vmcp: VMCP,
	entries: MCPCatalogEntry[]
): { component: VMCPComponent; entry: MCPCatalogEntry }[] {
	const byId = new Map(entries.map((entry) => [entry.id, entry]));
	return vmcpOutdatedComponents(vmcp).flatMap((component) => {
		// Updating only releases connections' older snapshots of a current component,
		// so its configuration is already up to date.
		if (vmcpComponentStatus(vmcp, component)?.connectionSnapshot) return [];
		const entry = byId.get(component.mcpServerCatalogEntryID);
		if (!entry || catalogConfigurationFields(entry).length === 0) return [];
		return [{ component, entry }];
	});
}

export function configurationWithRevealedValues(
	configuration: VMCPComponent['configuration'],
	revealed: Record<string, string> | undefined
): VMCPComponent['configuration'] {
	if (!configuration || !revealed) return configuration;
	return configuration.map((policy) => {
		if (policy.policy !== 'fixed' || policy.secretBinding) return policy;
		const value = revealed[policy.key];
		return value ? { ...policy, value } : policy;
	});
}

/**
 * Ordinary VMCP updates keep the stored catalog snapshot, so required keys that
 * the latest catalog no longer lists must still be sent. Values are omitted so
 * redacted secrets are not written back.
 */
export function configurationForSnapshotUpdate(
	component: VMCPComponent,
	next: NonNullable<VMCPComponent['configuration']>
): NonNullable<VMCPComponent['configuration']> {
	const nextKeys = new Set(next.map((policy) => policy.key));
	const snapshotFields = catalogConfigurationFields(component.catalogEntry);
	const retained = (component.configuration ?? []).flatMap((policy) => {
		if (nextKeys.has(policy.key)) return [];
		const field = snapshotFields.find((candidate) => candidate.key === policy.key);
		if (!field?.required || field.value || field.static || field.secretBinding) return [];
		return [
			{
				key: policy.key,
				policy: policy.policy,
				...(policy.secretBinding ? { secretBinding: policy.secretBinding } : {})
			}
		];
	});
	return retained.length === 0 ? next : [...next, ...retained];
}

const REDACTED_CONFIGURATION_VALUE = '******';

function suppliedConfigurationValue(value?: string) {
	if (!value || value === REDACTED_CONFIGURATION_VALUE) return undefined;
	return value;
}

export function configurationRetainingOmittedRequired(
	component: VMCPComponent,
	next: NonNullable<VMCPComponent['configuration']>
): NonNullable<VMCPComponent['configuration']> {
	const nextKeys = new Set(next.map((policy) => policy.key));
	const seeded = new Map((component.configuration ?? []).map((policy) => [policy.key, policy]));
	const retained = catalogConfigurationFields(component.catalogEntry).flatMap((field) => {
		if (nextKeys.has(field.key) || !field.required || field.static || field.secretBinding) {
			return [];
		}
		const policy = seeded.get(field.key);
		const type =
			policy?.policy === 'fixed' || policy?.policy === 'userAllowed' ? policy.policy : 'fixed';
		const value =
			type === 'fixed'
				? (suppliedConfigurationValue(field.value) ?? suppliedConfigurationValue(policy?.value))
				: undefined;
		return [{ key: field.key, policy: type, ...(value ? { value } : {}) }];
	});
	return retained.length === 0 ? next : [...next, ...retained];
}

export function vmcpComponentDiffServers(
	component: VMCPComponent,
	updatedEntry?: MCPCatalogEntry,
	status?: VMCPComponentStatus
): {
	fromServer?: MCPCatalogServer;
	toServer?: MCPCatalogEntry;
} {
	if (!updatedEntry) {
		return {};
	}

	// A current component needs an update only for connections that retain an older snapshot.
	const deployed = status?.connectionSnapshot ?? component.catalogEntry;
	return {
		fromServer: {
			id: component.mcpServerCatalogEntryID,
			manifest: stripInformationalManifestFields(deployed.manifest)
		} as MCPCatalogServer,
		toServer: {
			...updatedEntry,
			manifest: stripInformationalManifestFields(
				withUpdateTunnel(updatedEntry.manifest, status?.updateTunnelName)
			)
		}
	};
}

// A tunnel assigned to a Git-synced entry is not part of the entry's manifest, so the
// update's side of the diff takes the tunnel the update would deploy from the status.
function withUpdateTunnel<T extends { remoteConfig?: { tunnelName?: string } }>(
	manifest: T,
	tunnelName: string | undefined
): T {
	if (tunnelName === undefined || !manifest.remoteConfig) return manifest;
	const remoteConfig = { ...manifest.remoteConfig };
	if (tunnelName) {
		remoteConfig.tunnelName = tunnelName;
	} else {
		delete remoteConfig.tunnelName;
	}
	return { ...manifest, remoteConfig };
}

export function vmcpTunnelAssignmentErrors(vmcp: VMCP): { name: string; error: string }[] {
	return (vmcp.status?.components ?? []).flatMap((status) =>
		status.tunnelAssignmentError ? [{ name: status.name, error: status.tunnelAssignmentError }] : []
	);
}

// Snapshots never store tool previews, and neither previews nor informational
// catalog fields mark a component as needing an update, so the diff omits them.
function stripInformationalManifestFields<T extends object>(manifest: T): T {
	const stripped = { ...manifest } as Record<string, unknown>;
	for (const field of [
		'toolPreview',
		'metadata',
		'shortDescription',
		'description',
		'icon',
		'upgradeNote',
		'minObotVersion',
		'maxObotVersion'
	]) {
		delete stripped[field];
	}
	return stripped as T;
}

export function vmcpConnectURL(vmcp: VMCP) {
	if (!vmcp.status?.ready) return undefined;
	const link = vmcp.links?.connectURL || vmcp.links?.['mcp-connect'];
	if (link) return link;
	const origin = typeof window !== 'undefined' ? window.location.origin : '';
	return `${origin}/mcp-connect/${encodeURIComponent(vmcp.id)}`;
}

export function vmcpManifest(vmcp: VMCP): VMCPManifest {
	return {
		displayName: vmcp.displayName,
		description: vmcp.description,
		icon: vmcp.icon,
		toolSearch: vmcp.toolSearch,
		components: vmcp.components ?? [],
		profiles: vmcp.profiles
	};
}

export function catalogEntryToVMCPComponent(entry: MCPCatalogEntry): VMCPComponent {
	return {
		name: entry.manifest.name ?? entry.id,
		mcpCatalogID: DEFAULT_MCP_CATALOG_ID,
		mcpServerCatalogEntryID: entry.id,
		configuration: catalogConfigurationFields(entry)
			.filter((field) => field.required && !field.static)
			.map((field) => ({ key: field.key, policy: 'fixed', value: field.value })),
		catalogEntry: {
			manifest: entry.manifest,
			unsupportedTools: entry.unsupportedTools
		}
	};
}

export function hasVMcpComponentConfiguration(entry: {
	manifest: MCPCatalogEntry['manifest'];
}): boolean {
	const editable = catalogConfigurationFields(entry).some(
		(field) => !field.value && !field.static && !field.secretBinding
	);
	return editable || entry.manifest.runtime !== 'remote';
}

export function hasSensitiveCatalogValue(field: MCPConfig): boolean {
	// Current catalog entries expose the static marker, while legacy snapshots can carry a redacted value.
	return field.sensitive && Boolean(field.static || field.value);
}

export function catalogConfigurationFields(entry: {
	manifest: MCPCatalogEntry['manifest'];
}): MCPConfig[] {
	if (entry.manifest.config?.length) {
		return entry.manifest.config;
	}

	const { env, headers } = getManifestConfiguration(entry.manifest);
	return [
		...env.map((field) => ({
			...field,
			usage: (field.dynamicFile
				? 'dynamicFile'
				: field.file
					? 'file'
					: field.interpolated
						? 'interpolated'
						: 'env') as MCPConfig['usage']
		})),
		...headers.map((field) => ({
			...field,
			usage: 'header' as const
		}))
	];
}

export function vmcpComponentId(component: VMCPComponent) {
	return component.id || component.mcpServerCatalogEntryID || '';
}

// vmcpComponentName names a component of a vMCP by its ID, as the vMCP editor shows it. A component
// the vMCP does not have, or a vMCP not known, leaves the ID.
export function vmcpComponentName(vmcp: VMCP | undefined, componentID: string): string {
	const component = vmcp?.components?.find(
		(candidate) => vmcpComponentId(candidate) === componentID
	);
	return component?.name || component?.catalogEntry?.manifest?.name || componentID;
}

export function vmcpInstancePath(vmcpID: string, instanceID: string) {
	return `/vmcps/${vmcpID}/instance/${instanceID}`;
}

export function vmcpInstanceAuditLogsPath(vmcpID: string, userID: string) {
	return `/audit-logs?mcp_id=${encodeURIComponent(vmcpID)}&actor=${encodeURIComponent(userID)}`;
}

export type OAuthReturnParam = {
	key: string;
	value: string;
};

export function oauthReturnPath(pageURL: URL | ReadonlyURL, returnParam?: OAuthReturnParam) {
	if (!returnParam?.key || !returnParam.value) return;
	const returnURL = new URL(pageURL.toString());
	returnURL.searchParams.set(returnParam.key, returnParam.value);
	return `${returnURL.pathname}${returnURL.search}${returnURL.hash}`;
}

export function configureOAuthPath(
	entryID: string,
	pageURL: URL | ReadonlyURL,
	returnParam?: OAuthReturnParam
) {
	const params = new URLSearchParams({ 'configure-oauth': 'true' });
	const redirect = oauthReturnPath(pageURL, returnParam);
	if (redirect) params.set('oauth-redirect', redirect);
	return `/mcp-servers/c/${encodeURIComponent(entryID)}?${params.toString()}` as const;
}

export function handleConfigureOAuth(
	event: MouseEvent,
	entryID: string | undefined,
	pageURL: URL | ReadonlyURL,
	returnParam?: OAuthReturnParam
) {
	if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
		return;
	}
	if (!entryID) return;
	event.preventDefault();
	if (returnParam?.key && returnParam.value) {
		const url = new URL(pageURL.toString());
		url.searchParams.set(returnParam.key, returnParam.value);
		replaceState(url, {});
	}
	goto(configureOAuthPath(entryID, pageURL, returnParam));
}

export function vmcpComponentCatalogEntryPath(
	component: Pick<VMCPComponent, 'mcpServerCatalogEntryID'>,
	entry?: MCPCatalogEntry
) {
	const id = entry?.id || component.mcpServerCatalogEntryID;
	if (!id) return undefined;
	if (entry?.powerUserWorkspaceID) {
		return `/mcp-servers/c/${id}?wid=${encodeURIComponent(entry.powerUserWorkspaceID)}`;
	}
	return `/mcp-servers/c/${id}`;
}

/** Personal servers belong to a power user's workspace rather than the shared catalog. */
export function isWorkspaceOwned(entry: MCPCatalogEntry | VMCP) {
	return Boolean(
		('powerUserWorkspaceID' in entry && entry.powerUserWorkspaceID) ||
		('powerUserID' in entry && entry.powerUserID) ||
		('userID' in entry && entry.userID)
	);
}

export function parseSelectedFilterIds(selected: string) {
	return selected
		.split(',')
		.map((id) => id.trim())
		.filter(Boolean);
}

function componentServerIds(vmcp: VMCP) {
	return (vmcp.components ?? [])
		.map((component) => component.mcpServerCatalogEntryID || component.id)
		.filter((id): id is string => Boolean(id));
}

function componentServerCount(vmcp: VMCP) {
	return vmcp.components?.length ?? 0;
}

function sortFilterOptions(options: VMcpFilterOption[]) {
	return options.sort((a, b) => a.label.localeCompare(b.label, undefined, { sensitivity: 'base' }));
}

const QUERY_MATCH_WEIGHT_NAME = 2;
const QUERY_MATCH_WEIGHT_DESCRIPTION = 1;
const QUERY_MATCH_WEIGHT_OWNER = 1;

function textContains(text: string | undefined, needle: string) {
	return Boolean(text?.toLowerCase().includes(needle));
}

export function queryMatchScore(
	item: MCPCatalogEntry | MCPCatalogServer | VMCP,
	query: string,
	owners?: Map<string, OrgUser>
) {
	const needle = query.trim().toLowerCase();
	if (!needle) return 0;

	let score = 0;

	if ('displayName' in item) {
		if (textContains(item.displayName, needle)) {
			score = Math.max(score, QUERY_MATCH_WEIGHT_NAME);
		}
		if (textContains(item.description, needle)) {
			score = Math.max(score, QUERY_MATCH_WEIGHT_DESCRIPTION);
		}
		if (owners && item.creatorUserID) {
			const owner = owners.get(item.creatorUserID);
			if (
				owner &&
				(textContains(owner.username, needle) ||
					textContains(owner.email, needle) ||
					textContains(owner.displayName, needle))
			) {
				score = Math.max(score, QUERY_MATCH_WEIGHT_OWNER);
			}
		}
	} else {
		const { name, description, shortDescription } = item.manifest;
		if (textContains(name, needle)) {
			score = Math.max(score, QUERY_MATCH_WEIGHT_NAME);
		}
		if (textContains(description, needle) || textContains(shortDescription, needle)) {
			score = Math.max(score, QUERY_MATCH_WEIGHT_DESCRIPTION);
		}
	}

	return score;
}

function compareWithQueryMatch<T>(
	a: T,
	b: T,
	scoreOf: (item: T) => number,
	compare: (left: T, right: T) => number,
	rankByQuery: boolean
) {
	if (rankByQuery) {
		const byScore = scoreOf(b) - scoreOf(a);
		if (byScore !== 0) return byScore;
	}
	return compare(a, b);
}

function matchesVMcpQuery(vmcp: VMCP, query: string, owners: Map<string, OrgUser>) {
	if (!query) return true;
	return queryMatchScore(vmcp, query, owners) > 0;
}

export function matchesVMcpFilters(
	vmcp: VMCP,
	filters: VMcpFilters,
	owners: Map<string, OrgUser>,
	context?: VMcpFilterContext
) {
	const query = (filters.query ?? '').trim();
	const componentIds = parseSelectedFilterIds(filters.components ?? '');
	const statusIds = parseSelectedFilterIds(filters.status ?? '');
	const creatorIds = parseSelectedFilterIds(filters.creators ?? '');
	if (!query && componentIds.length === 0 && statusIds.length === 0 && creatorIds.length === 0) {
		return true;
	}
	const matchesComponents =
		componentIds.length === 0 || componentIds.some((id) => componentServerIds(vmcp).includes(id));
	const matchesStatus =
		statusIds.length === 0 ||
		Boolean(
			context?.userId &&
			statusIds.some((status) =>
				vmcpMatchesStatusFilter(
					vmcp,
					status as VMcpStatusFilter,
					context.instances ?? [],
					context.userId!
				)
			)
		);
	const matchesCreators =
		creatorIds.length === 0 ||
		Boolean(vmcp.creatorUserID && creatorIds.includes(vmcp.creatorUserID));
	return (
		matchesVMcpQuery(vmcp, query, owners) && matchesComponents && matchesStatus && matchesCreators
	);
}

export function filterVMcps(
	vmcps: VMCP[],
	filters: VMcpFilters,
	owners: Map<string, OrgUser>,
	context?: VMcpFilterContext
) {
	const query = (filters.query ?? '').trim();
	const componentIds = parseSelectedFilterIds(filters.components ?? '');
	const statusIds = parseSelectedFilterIds(filters.status ?? '');
	const creatorIds = parseSelectedFilterIds(filters.creators ?? '');
	if (!query && componentIds.length === 0 && statusIds.length === 0 && creatorIds.length === 0) {
		return vmcps;
	}
	return vmcps.filter((vmcp) => matchesVMcpFilters(vmcp, filters, owners, context));
}

export function buildVMcpComponentFilterOptions(
	vmcps: VMCP[],
	componentName?: (id: string) => string | undefined
): VMcpFilterOption[] {
	const options: VMcpFilterOption[] = [];
	const seen = new Set<string>();
	for (const vmcp of vmcps) {
		for (const component of vmcp.components ?? []) {
			const id = component.mcpServerCatalogEntryID || component.id;
			if (!id || seen.has(id)) continue;
			seen.add(id);
			options.push({
				id,
				label: componentName?.(id) || component.name || component.catalogEntry?.manifest?.name || id
			});
		}
	}
	return sortFilterOptions(options);
}

export function buildVMcpCreatorFilterOptions(
	vmcps: VMCP[],
	users: Map<string, OrgUser>
): VMcpFilterOption[] {
	const options: VMcpFilterOption[] = [];
	const seen = new Set<string>();
	for (const vmcp of vmcps) {
		const id = vmcp.creatorUserID;
		if (!id || seen.has(id)) continue;
		seen.add(id);
		options.push({ id, label: getUserDisplayName(users, id) });
	}
	return sortFilterOptions(options);
}

function compareNames(a: VMCP, b: VMCP) {
	return (a.displayName ?? '').localeCompare(b.displayName ?? '', undefined, {
		sensitivity: 'base'
	});
}

export function sortVMcps(
	vmcps: VMCP[],
	sortBy: VMcpSortBy,
	query?: string,
	owners?: Map<string, OrgUser>,
	direction: VMcpSortDirection = 'asc'
) {
	const trimmedQuery = (query ?? '').trim();
	const rankByQuery = Boolean(trimmedQuery);
	const scoreOf = (vmcp: VMCP) => queryMatchScore(vmcp, trimmedQuery, owners);
	const directed = direction === 'desc' ? -1 : 1;
	const compare = (a: VMCP, b: VMCP) => {
		if (sortBy === 'created') {
			return directed * (a.created ?? '').localeCompare(b.created ?? '') || compareNames(a, b);
		}
		if (sortBy === 'componentServers') {
			return directed * (componentServerCount(a) - componentServerCount(b)) || compareNames(a, b);
		}
		return directed * compareNames(a, b);
	};
	return [...vmcps].sort((a, b) => compareWithQueryMatch(a, b, scoreOf, compare, rankByQuery));
}

export type McpServerSortBy = 'nameAsc' | 'nameDesc' | 'created' | 'popularity';

export const MCP_SERVER_SORT_OPTIONS: Array<{ id: McpServerSortBy; label: string }> = [
	{ id: 'nameAsc', label: m.vmcps_sort_alphabetical_asc() },
	{ id: 'nameDesc', label: m.vmcps_sort_alphabetical_desc() },
	{ id: 'created', label: m.vmcps_sort_created_date() },
	{ id: 'popularity', label: m.vmcps_sort_most_popular() }
];

function normalizeServerName(name: string) {
	return name.toLowerCase().replace(/[_-]+/g, ' ').replace(/\s+/g, ' ').trim();
}

const MCP_SERVER_POPULARITY_RANK = new Map(
	MCP_SERVER_POPULARITY_ORDER.map((name, index) => [name, index])
);

function popularityRank(entry: MCPCatalogEntry) {
	const key = normalizeServerName(entry.manifest.name ?? '');
	const exact = MCP_SERVER_POPULARITY_RANK.get(key as (typeof MCP_SERVER_POPULARITY_ORDER)[number]);
	if (exact !== undefined) return exact;

	for (const suffix of [' official', ' workspace', ' cloud']) {
		if (!key.endsWith(suffix)) continue;
		const base = MCP_SERVER_POPULARITY_RANK.get(
			key.slice(0, -suffix.length).trim() as (typeof MCP_SERVER_POPULARITY_ORDER)[number]
		);
		if (base !== undefined) return base;
	}

	return MCP_SERVER_POPULARITY_ORDER.length;
}

function compareCatalogNames(a: MCPCatalogEntry, b: MCPCatalogEntry) {
	return (a.manifest.name ?? '').localeCompare(b.manifest.name ?? '', undefined, {
		sensitivity: 'base'
	});
}

export function sortMcpServers(
	entries: MCPCatalogEntry[],
	sortBy: McpServerSortBy,
	query?: string
) {
	const trimmedQuery = (query ?? '').trim();
	const rankByQuery = Boolean(trimmedQuery);
	const scoreOf = (entry: MCPCatalogEntry) => queryMatchScore(entry, trimmedQuery);
	const compare = (a: MCPCatalogEntry, b: MCPCatalogEntry) => {
		if (sortBy === 'created') {
			return (b.created ?? '').localeCompare(a.created ?? '') || compareCatalogNames(a, b);
		}
		if (sortBy === 'nameDesc') {
			return compareCatalogNames(b, a);
		}
		if (sortBy === 'popularity') {
			return popularityRank(a) - popularityRank(b) || compareCatalogNames(a, b);
		}
		return compareCatalogNames(a, b);
	};
	return [...entries].sort((a, b) => compareWithQueryMatch(a, b, scoreOf, compare, rankByQuery));
}

export function entryCategories(entry: MCPCatalogEntry) {
	return (entry.manifest.metadata?.categories ?? '')
		.split(',')
		.map((category) => category.trim())
		.filter(Boolean);
}

/** True when no categories are selected, or when the entry has any selected category (OR). */
export function matchesMcpServerCategoryFilters(entry: MCPCatalogEntry, selected: string[]) {
	if (selected.length === 0) return true;
	const categories = entryCategories(entry);
	return selected.some((category) => categories.includes(category));
}

export function filterMcpServersByCategories(entries: MCPCatalogEntry[], selected: string) {
	const ids = parseSelectedFilterIds(selected);
	if (ids.length === 0) return entries;
	return entries.filter((entry) => matchesMcpServerCategoryFilters(entry, ids));
}

export function buildMcpServerFilterOptions(entries: MCPCatalogEntry[]): VMcpFilterOption[] {
	const options: VMcpFilterOption[] = [];
	const seen = new Set<string>();

	for (const entry of entries) {
		for (const category of entryCategories(entry)) {
			if (seen.has(category)) continue;
			seen.add(category);
			options.push({ id: category, label: category });
		}
	}

	return options.sort((a, b) => a.label.localeCompare(b.label, undefined, { sensitivity: 'base' }));
}

export function matchesQuery(
	item: MCPCatalogEntry | MCPCatalogServer | VMCP,
	query: string,
	owners?: Map<string, OrgUser>
) {
	return queryMatchScore(item, query, owners) > 0;
}

export function distanceToRect(rect: RectLike, point: Point) {
	const dx = Math.max(rect.left - point.x, 0, point.x - rect.right);
	const dy = Math.max(rect.top - point.y, 0, point.y - rect.bottom);
	return Math.hypot(dx, dy);
}

export function borderAnchor(rect: RectLike, point: Point): Point {
	const centerX = rect.left + rect.width / 2;
	const centerY = rect.top + rect.height / 2;
	const dx = point.x - centerX;
	const dy = point.y - centerY;
	if (dx === 0 && dy === 0) return { x: centerX, y: centerY };

	const scaleX = dx === 0 ? Infinity : rect.width / 2 / Math.abs(dx);
	const scaleY = dy === 0 ? Infinity : rect.height / 2 / Math.abs(dy);
	const scale = Math.min(1, scaleX, scaleY);
	return { x: centerX + dx * scale, y: centerY + dy * scale };
}

/**
 * Polyline approximating a sine arch between two points, sampled along the straight
 * segment and displaced along its normal. `sin(pi * u)` pins both ends to the anchors,
 * and a single traveling harmonic driven by `phase` makes the wire shimmer while it is held.
 */
export function buildWirePath(from: Point, to: Point, phase = 0) {
	const dx = to.x - from.x;
	const dy = to.y - from.y;
	const distance = Math.hypot(dx, dy);
	if (distance < 1) {
		return `M${from.x.toFixed(1)},${from.y.toFixed(1)}`;
	}

	const angle = Math.atan2(dy, dx);
	const normalX = Math.cos(angle + Math.PI / 2);
	const normalY = Math.sin(angle + Math.PI / 2);
	const arch = Math.min(distance * 0.18, WIRE_MAX_ARCH_PX);

	const points: string[] = [];
	for (let step = 0; step <= WIRE_SEGMENTS; step++) {
		const u = step / WIRE_SEGMENTS;
		const displacement =
			arch * Math.sin(Math.PI * u) * (1 + 0.15 * Math.sin(2 * Math.PI * u - phase));
		const x = from.x + dx * u + normalX * displacement;
		const y = from.y + dy * u + normalY * displacement;
		points.push(`${step === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`);
	}
	return points.join(' ');
}

export function resolveVMcpComponents(
	vmcp: Pick<VMCP, 'components'> & Partial<Pick<VMCP, 'status'>>
): VMcpComponentView[] {
	return (vmcp.components ?? []).map((component, index) => {
		const manifest = component.catalogEntry?.manifest;
		const id = vmcpComponentId(component) || `component-${index}`;
		const status = vmcp.status?.components?.find((status) => status.name === component.name);
		return {
			key: id,
			name: component.name || manifest?.name || id || m.vmcps_unknown_server(),
			icon: manifest?.icon,
			description: manifest?.shortDescription || manifest?.description,
			id,
			toolOverrides: component.toolOverrides,
			toolPreview: manifest?.toolPreview,
			tunnelAssignmentError: status?.tunnelAssignmentError
		};
	});
}

function mcpConfigKey(name: string, id: string, used: Set<string>) {
	let key = name.trim() || id;
	if (used.has(key)) {
		key = `${key} (${id})`;
	}
	used.add(key);
	return key;
}

export function vmcpLocalhostCallbackPaths(vmcp: VMCP): string[] {
	if (vmcp.localhostCallbackPaths) return vmcp.localhostCallbackPaths;
	return [
		...new Set(
			(vmcp.components ?? []).flatMap((component) =>
				getLocalhostCallbackPaths(component.catalogEntry?.manifest?.remoteConfig)
			)
		)
	];
}

export function vmcpRequiresLocalhostCallback(vmcp: VMCP) {
	return vmcpLocalhostCallbackPaths(vmcp).length > 0;
}

function connectionMcpServers(vmcps: VMCP[]) {
	const used = new Set<string>();
	const servers: Record<string, { type: 'http'; url: string }> = {};
	for (const vmcp of vmcps) {
		const url = vmcpConnectURL(vmcp);
		if ((vmcp.components ?? []).length === 0) continue;
		if (!url) continue;
		servers[mcpConfigKey(vmcp.displayName || vmcp.id, vmcp.id, used)] = { type: 'http', url };
	}
	return servers;
}

function toTomlQuotedKey(name: string) {
	if (/^[A-Za-z0-9_-]+$/.test(name)) return name;
	return JSON.stringify(name);
}

export function buildConnectAllSnippets(
	clientId: AiClient,
	vmcps: VMCP[],
	admin: boolean
): { id: string; label: string; value: string }[] {
	const servers = connectionMcpServers(vmcps);
	if (clientId === AiClient.Codex) {
		const value = Object.entries(servers)
			.map(
				([name, server]) =>
					`[mcp_servers.${toTomlQuotedKey(name)}]\n` + `url = ${JSON.stringify(server.url)}`
			)
			.join('\n\n');
		return [{ id: 'codex-config-toml', label: 'config.toml', value }];
	}

	if (clientId === AiClient.VSCode) {
		return [
			{
				id: 'vscode-mcp-json',
				label: 'mcp.json',
				value: JSON.stringify({ servers }, null, 2)
			}
		];
	}

	if (clientId === AiClient.Claude && admin) {
		const config = {
			allowedMcpServers: Object.values(servers).map((server) => ({ serverUrl: server.url }))
		};
		return [
			{
				id: 'claude-settings-json',
				label: 'Claude Enterprise',
				value: JSON.stringify(config, null, 2)
			},
			{
				id: `${clientId}-mcp-json`,
				label: 'mcp.json',
				value: JSON.stringify({ mcpServers: servers }, null, 2)
			}
		];
	}

	return [
		{
			id: `${clientId}-mcp-json`,
			label: 'mcp.json',
			value: JSON.stringify({ mcpServers: servers }, null, 2)
		}
	];
}

/** Servers without tool overrides only report a preview, so those totals are approximate. */
export function getToolCounts(componentServers: VMcpComponentView[]) {
	let enabled = 0;
	let total = 0;
	let approximate = false;
	for (const component of componentServers) {
		if (component.toolOverrides) {
			enabled += component.toolOverrides.filter((tool) => tool.enabled === true).length;
			total += component.toolOverrides.length;
			continue;
		}
		approximate = true;
		const previewCount = component.toolPreview?.length ?? 0;
		enabled += previewCount;
		total += previewCount;
	}
	return { enabled, total, approximate };
}

export function getDisplayListText(names: string[], maxLength: number = 5) {
	if (names.length <= 1) return names[0] ?? '';
	const rest = names.slice(0, names.length > maxLength ? maxLength - 1 : -1);
	const last =
		names.length > maxLength
			? m.vmcps_list_n_others({ count: names.length - (maxLength - 1) })
			: (names.at(-1) ?? '');
	return m.vmcps_list_and({ rest: rest.join(', '), last });
}

export function getVMcpCreator(
	vmcp: VMCP,
	usersMap: Map<string, OrgUser>,
	includePrefix = true,
	excludeMe = false
) {
	let creator = '';
	if (vmcp.creatorUserID) {
		creator =
			vmcp.creatorUserID === profile.current.id && !excludeMe
				? m.vmcps_creator_me()
				: getUserDisplayName(usersMap, vmcp.creatorUserID);
	}

	return includePrefix && creator ? m.vmcps_created_by_named({ name: creator }) : creator;
}
