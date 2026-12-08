// Data for the Dashboard hub's headline band and area cards.
import { AdminService, UserService } from '$lib/services';
import { withoutInternalServers } from '$lib/services/dashboard/utils';

const DAY_MS = 86_400_000;
const quiet = { dontLogErrors: true };

export function lastDays(days: number, now = new Date()) {
	return { start: new Date(now.getTime() - days * DAY_MS), end: now };
}

function valueOf<T>(r: PromiseSettledResult<T>): T | undefined {
	return r.status === 'fulfilled' ? r.value : undefined;
}

function requireOne(results: PromiseSettledResult<unknown>[]) {
	if (results.every((r) => r.status === 'rejected')) {
		throw (results[0] as PromiseRejectedResult).reason;
	}
}

// LLM gateway

export interface LLMSummary {
	spend: number;
	requests: number;
	successRate?: number;
	modelCount: number;
	topModel?: { model: string; provider: string; spend: number; requests: number };
	buckets: number[];
}

export async function loadLLM(): Promise<LLMSummary> {
	const stats = await AdminService.getTokenUsageStats(lastDays(7), {}, quiet);
	const top = stats.topModelsBySpend?.[0] ?? stats.topModelsByRequests?.[0];
	return {
		spend: stats.totals.totalSpend,
		requests: stats.totals.requests,
		successRate:
			stats.totals.requests > 0 ? stats.totals.successes / stats.totals.requests : undefined,
		modelCount:
			stats.modelCount ??
			Math.max(stats.topModelsBySpend?.length ?? 0, stats.topModelsByRequests?.length ?? 0),
		topModel: top
			? { model: top.model, provider: top.provider, spend: top.totalSpend, requests: top.requests }
			: undefined,
		buckets: (stats.buckets ?? []).map((b) => b.requests)
	};
}

// MCP

export interface MCPServerUsage {
	name: string;
	count: number;
	mcpID: string;
	serverName: string;
}

export interface MCPUsageSummary {
	toolCalls: number;
	uniqueUsers: number;
	topServers: MCPServerUsage[];
}

export async function loadMCPUsage(): Promise<MCPUsageSummary> {
	const { start, end } = lastDays(7);
	const stats = withoutInternalServers(
		await UserService.listMcpAuditLogUsageStats(
			{ start_time: start.toISOString(), end_time: end.toISOString() },
			quiet
		)
	);
	// totalCalls and uniqueUsers count every MCP request (initialize, tools/list, …) and include
	// internal servers, so both come from the external servers' tools/call rows instead.
	const toolCalls = stats.items.flatMap((s) => s.toolCalls ?? []);
	const users = new Set(
		toolCalls.flatMap((t) => (t.items ?? []).map((i) => i.userID)).filter(Boolean)
	);
	const servers = new Map<string, MCPServerUsage>();
	for (const server of stats.items) {
		const count = (server.toolCalls ?? []).reduce((sum, call) => sum + call.callCount, 0);
		if (count <= 0) continue;
		const name = server.mcpServerDisplayName || server.mcpServerName || server.mcpID;
		if (!name) continue;
		const existing = servers.get(name);
		if (existing) {
			existing.count += count;
		} else {
			servers.set(name, {
				name,
				count,
				mcpID: server.mcpID,
				serverName: server.mcpServerName ?? ''
			});
		}
	}
	return {
		toolCalls: toolCalls.reduce((sum, t) => sum + t.callCount, 0),
		uniqueUsers: users.size,
		topServers: [...servers.values()].sort((a, b) => b.count - a.count).slice(0, 3)
	};
}

export interface MCPCatalogIcon {
	id: string;
	name: string;
	icon: string;
}

export interface MCPInventorySummary {
	vmcps?: number;
	catalogEntries?: number;
	icons: MCPCatalogIcon[];
}

export async function loadMCPInventory(allVMCPs: boolean): Promise<MCPInventorySummary> {
	const results = await Promise.allSettled([
		UserService.listVMCPs({ all: allVMCPs, minimal: true, ...quiet }),
		UserService.listMCPs({ minimal: true, ...quiet })
	]);
	requireOne(results);
	const [vmcps, entries] = results;
	const entryList = valueOf(entries)?.filter((entry) => !entry.deleted);
	return {
		vmcps: valueOf(vmcps)?.length,
		catalogEntries: entryList?.length,
		icons: (entryList ?? []).flatMap((entry) => {
			const icon = entry.manifest?.icon;
			if (!icon) return [];
			return [{ id: entry.id, name: entry.manifest.name ?? '', icon }];
		})
	};
}

// Skills

export interface SkillsSummary {
	skills: number;
	sources: number;
	invalid: number;
}

export async function loadSkills(all: boolean): Promise<SkillsSummary> {
	const skills = all
		? await AdminService.listAllSkills(quiet)
		: await UserService.listSkills(quiet);
	const live = skills.filter((s) => !s.deleted);
	return {
		skills: live.length,
		sources: new Set(live.map((s) => s.repoURL || s.repoID).filter(Boolean)).size,
		invalid: live.filter((s) => s.valid === false || !!s.validationError).length
	};
}

// Claude environments

export interface ClaudeSummary {
	environments?: number;
	running?: number;
	sessions?: number;
	blockedEgress?: number;
}

// Sessions and egress only exist on Kubernetes with Claude environments enabled; on Docker only
// the environments config is loaded.
export async function loadClaude(admin: boolean, sessionsEnabled: boolean): Promise<ClaudeSummary> {
	const { start, end } = lastDays(7);
	const unavailable = () => Promise.reject(new Error('not available'));
	const results = await Promise.allSettled([
		UserService.getClaudeConfig(quiet),
		sessionsEnabled ? UserService.listClaudeSessions({ all: admin, ...quiet }) : unavailable(),
		admin && sessionsEnabled
			? AdminService.listEgressAuditLogs(
					{
						outcome: 'denied',
						startTime: start.toISOString(),
						endTime: end.toISOString(),
						limit: 1
					},
					quiet
				)
			: unavailable()
	]);
	requireOne(sessionsEnabled ? results.slice(0, 2) : results.slice(0, 1));
	const [config, sessions, egress] = results;
	const list = valueOf(sessions);
	return {
		environments: valueOf(config)?.environments?.length,
		running: list?.filter((s) => s.status.state === 'RUNNING' && !s.spec.claudeDone).length,
		sessions: list?.length,
		blockedEgress: valueOf(egress)?.total
	};
}

// Devices

export interface DeviceHighlight {
	kind: 'client' | 'mcp';
	name: string;
	devices: number;
}

export interface DevicesSummary {
	devices: number;
	users: number;
	clients: number;
	mcpServers: number;
	skills: number;
	highlights: DeviceHighlight[];
}

export async function loadDevices(): Promise<DevicesSummary> {
	const { start, end } = lastDays(30);
	const stats = await AdminService.getDeviceScanStats(
		{ start: start.toISOString(), end: end.toISOString() },
		quiet
	);
	const topOf = <T extends { name: string; deviceCount: number }>(
		rows: T[] | null | undefined,
		kind: DeviceHighlight['kind']
	): DeviceHighlight | undefined => {
		const top = [...(rows ?? [])].sort((a, b) => b.deviceCount - a.deviceCount)[0];
		return top && top.deviceCount > 0
			? { kind, name: top.name, devices: top.deviceCount }
			: undefined;
	};
	return {
		devices: stats.deviceCount ?? 0,
		users: stats.userCount ?? 0,
		clients: stats.clients?.length ?? 0,
		mcpServers: stats.mcpServers?.length ?? 0,
		skills: stats.skills?.length ?? 0,
		highlights: [topOf(stats.clients, 'client'), topOf(stats.mcpServers, 'mcp')]
			.filter((item): item is DeviceHighlight => !!item)
			.sort((a, b) => b.devices - a.devices)
	};
}

// Identity

export interface UsersSummary {
	users: number;
	active: number;
	newUsers: number;
}

export async function loadUsers(): Promise<UsersSummary> {
	const users = await UserService.listUsers(quiet);
	const { start } = lastDays(7);
	const since = Date.UTC(start.getUTCFullYear(), start.getUTCMonth(), start.getUTCDate());
	return {
		users: users.length,
		active: users.filter((u) => u.lastActiveDay && new Date(u.lastActiveDay).getTime() >= since)
			.length,
		newUsers: users.filter((u) => u.created && new Date(u.created).getTime() >= since).length
	};
}
