// Data for the Dashboard hub's headline band and area cards.
import { AdminService, UserService } from '$lib/services';
import { topServersFromStats, withoutInternalServers } from '$lib/services/dashboard/utils';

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
	topModel?: { model: string; spend: number; requests: number };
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
		topModel: top ? { model: top.model, spend: top.totalSpend, requests: top.requests } : undefined,
		buckets: (stats.buckets ?? []).map((b) => b.requests)
	};
}

// MCP

export interface MCPUsageSummary {
	toolCalls: number;
	uniqueUsers: number;
	topServer?: { name: string; count: number };
}

export async function loadMCPUsage(): Promise<MCPUsageSummary> {
	const { start, end } = lastDays(7);
	const stats = withoutInternalServers(
		await UserService.listMcpAuditLogUsageStats(
			{ start_time: start.toISOString(), end_time: end.toISOString() },
			quiet
		)
	);
	const top = topServersFromStats(stats)[0];
	// totalCalls and uniqueUsers count every MCP request (initialize, tools/list, …) and include
	// internal servers, so both come from the external servers' tools/call rows instead.
	const toolCalls = stats.items.flatMap((s) => s.toolCalls ?? []);
	const users = new Set(
		toolCalls.flatMap((t) => (t.items ?? []).map((i) => i.userID)).filter(Boolean)
	);
	return {
		toolCalls: toolCalls.reduce((sum, t) => sum + t.callCount, 0),
		uniqueUsers: users.size,
		topServer: top ? { name: top.serverName, count: top.count } : undefined
	};
}

export interface MCPInventorySummary {
	vmcps?: number;
	catalogEntries?: number;
}

export async function loadMCPInventory(allVMCPs: boolean): Promise<MCPInventorySummary> {
	const results = await Promise.allSettled([
		UserService.listVMCPs({ all: allVMCPs, minimal: true, ...quiet }),
		UserService.listMCPs({ minimal: true, ...quiet })
	]);
	requireOne(results);
	const [vmcps, entries] = results;
	return { vmcps: valueOf(vmcps)?.length, catalogEntries: valueOf(entries)?.length };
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

export interface DevicesSummary {
	devices: number;
	users: number;
	clients: number;
	mcpServers: number;
	skills: number;
	topClient?: { name: string; devices: number };
}

export async function loadDevices(): Promise<DevicesSummary> {
	const { start, end } = lastDays(30);
	const stats = await AdminService.getDeviceScanStats(
		{ start: start.toISOString(), end: end.toISOString() },
		quiet
	);
	const top = [...(stats.clients ?? [])].sort((a, b) => b.deviceCount - a.deviceCount)[0];
	return {
		devices: stats.deviceCount ?? 0,
		users: stats.userCount ?? 0,
		clients: stats.clients?.length ?? 0,
		mcpServers: stats.mcpServers?.length ?? 0,
		skills: stats.skills?.length ?? 0,
		topClient: top ? { name: top.name, devices: top.deviceCount } : undefined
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
	const since = start.getTime();
	return {
		users: users.length,
		active: users.filter((u) => u.lastActiveDay && new Date(u.lastActiveDay).getTime() >= since)
			.length,
		newUsers: users.filter((u) => u.created && new Date(u.created).getTime() >= since).length
	};
}
