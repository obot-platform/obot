import {
	transformAvgToolCallResponseTime,
	transformTopServerUsage,
	transformTopToolCalls
} from '$lib/components/admin/usage/utils';
import type { McpAuditLogUsageStats, McpAuthLogUsageStatItem } from '$lib/services';
import type { TopServerUsageRow, TopToolCallRow } from './types';

export function topToolCallsFromStats(stats: McpAuditLogUsageStats | undefined): TopToolCallRow[] {
	return transformTopToolCalls(stats).map((t) => ({
		compositeKey: t.toolName,
		toolLabel: t.toolName,
		count: t.count,
		serverDisplayName: t.serverDisplayName
	}));
}

export function topServersFromStats(stats: McpAuditLogUsageStats | undefined): TopServerUsageRow[] {
	return transformTopServerUsage(stats);
}

export function avgToolCallResponseTimeFromStats(stats: McpAuditLogUsageStats | undefined) {
	return transformAvgToolCallResponseTime(stats);
}

function isInternalServer(s: McpAuthLogUsageStatItem): boolean {
	return (
		s.mcpID.startsWith('sms1') ||
		s.mcpServerDisplayName.startsWith('nba1') ||
		s.mcpServerDisplayName.startsWith('Obot ')
	);
}

function callsOf(s: McpAuthLogUsageStatItem): number {
	return (
		(s.toolCalls ?? []).reduce((sum, t) => sum + t.callCount, 0) +
		(s.resourceReads ?? []).reduce((sum, r) => sum + r.readCount, 0) +
		(s.promptReads ?? []).reduce((sum, p) => sum + p.readCount, 0)
	);
}

export function withoutInternalServers(stats: McpAuditLogUsageStats): McpAuditLogUsageStats {
	const items = stats.items ?? [];
	const internal = items.filter(isInternalServer);
	if (internal.length === 0) return { ...stats, items };
	const internalCalls = internal.reduce((sum, s) => sum + callsOf(s), 0);
	return {
		...stats,
		items: items.filter((s) => !isInternalServer(s)),
		totalCalls: Math.max(0, (stats.totalCalls ?? 0) - internalCalls)
	};
}
