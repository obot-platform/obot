import { auditLogAgentID } from '$lib/auditlogs';
import { m } from '$lib/i18n';
import type { OrgUser, TokenUsage } from '$lib/services';
import {
	agentActorValue,
	agentDisplayName,
	agentKeyMask,
	parseAgentActor,
	type AgentLookup
} from '$lib/services/agent-identities/helpers';
import { getUserDisplayName, withDisabledMarker } from '$lib/utils';
import type { ModelStatId } from './constants';
import {
	differenceInCalendarDays,
	differenceInHours,
	differenceInMinutes,
	startOfMinute,
	startOfHour,
	startOfDay,
	startOfWeek,
	startOfMonth
} from 'date-fns';

type BucketKind =
	| 'minute'
	| '5min'
	| '10min'
	| 'hour'
	| '2hour'
	| '4hour'
	| 'day'
	| 'week'
	| 'month';

const MAX_MINUTE_BUCKETS = 24;
const MAX_HOUR_BUCKETS = 24;

export function getBucketKind(rangeStart: Date, rangeEnd: Date): BucketKind {
	const hours = differenceInHours(rangeEnd, rangeStart);
	if (hours <= 2) {
		const totalMinutes = differenceInMinutes(rangeEnd, rangeStart) + 1;
		if (totalMinutes > MAX_MINUTE_BUCKETS) {
			const fiveMinBuckets = Math.ceil(totalMinutes / 5);
			return fiveMinBuckets > MAX_MINUTE_BUCKETS ? '10min' : '5min';
		}
		return 'minute';
	}
	if (hours <= 48) {
		const totalHours = hours + 1;
		if (totalHours > MAX_HOUR_BUCKETS) {
			const twoHourBuckets = Math.ceil(totalHours / 2);
			return twoHourBuckets > MAX_HOUR_BUCKETS ? '4hour' : '2hour';
		}
		return 'hour';
	}
	const days = differenceInCalendarDays(rangeEnd, rangeStart) + 1;
	if (days <= 14) return 'day';
	if (days <= 84) return 'week';
	return 'month';
}

function startOfFiveMinutes(date: Date): Date {
	const d = startOfMinute(new Date(date));
	const m = d.getMinutes();
	d.setMinutes(Math.floor(m / 5) * 5, 0, 0);
	return d;
}

function startOfTenMinutes(date: Date): Date {
	const d = startOfMinute(new Date(date));
	const m = d.getMinutes();
	d.setMinutes(Math.floor(m / 10) * 10, 0, 0);
	return d;
}

function startOfTwoHours(date: Date): Date {
	const d = startOfHour(new Date(date));
	const h = d.getHours();
	d.setHours(Math.floor(h / 2) * 2, 0, 0, 0);
	return d;
}

function startOfFourHours(date: Date): Date {
	const d = startOfHour(new Date(date));
	const h = d.getHours();
	d.setHours(Math.floor(h / 4) * 4, 0, 0, 0);
	return d;
}

export function getBucketStart(date: Date, kind: BucketKind): Date {
	const d = new Date(date);
	if (kind === 'minute') return startOfMinute(d);
	if (kind === '5min') return startOfFiveMinutes(d);
	if (kind === '10min') return startOfTenMinutes(d);
	if (kind === 'hour') return startOfHour(d);
	if (kind === '2hour') return startOfTwoHours(d);
	if (kind === '4hour') return startOfFourHours(d);
	if (kind === 'day') return startOfDay(d);
	if (kind === 'week') return startOfWeek(d, { weekStartsOn: 1 });
	return startOfMonth(d);
}

export type TimelineBucketRow = {
	date: string;
	category: string;
	inputTokens: number;
	outputTokens: number;
	totalTokens: number;
	cacheReadTokens: number;
	cacheWriteTokens: number;
	thinkingTokens: number;
	inputSpend: number;
	cacheReadSpend: number;
	cacheWriteSpend: number;
	outputSpend: number;
	totalSpend: number;
	bucketTokens: number;
	bucketSpend: number;
};

export function aggregateTimelineDataByBucket(
	data: {
		date: string | Date;
		category: string;
		inputTokens?: number;
		outputTokens?: number;
		totalTokens?: number;
		cacheReadTokens?: number;
		cacheWriteTokens?: number;
		thinkingTokens?: number;
		inputSpend?: number;
		cacheReadSpend?: number;
		cacheWriteSpend?: number;
		outputSpend?: number;
		totalSpend?: number;
		bucketTokens?: number;
		bucketSpend?: number;
	}[],
	rangeStart: Date,
	rangeEnd: Date
): TimelineBucketRow[] {
	if (data.length === 0) return [];
	const kind = getBucketKind(rangeStart, rangeEnd);
	const bucketToCategoryToTotals = new Map<
		string,
		Map<string, Omit<TimelineBucketRow, 'date' | 'category'>>
	>();
	for (const row of data) {
		const bucketKey = getBucketStart(new Date(row.date), kind).toISOString();
		let byCat = bucketToCategoryToTotals.get(bucketKey);
		if (!byCat) {
			byCat = new Map();
			bucketToCategoryToTotals.set(bucketKey, byCat);
		}
		const cat = row.category;
		const t = byCat.get(cat) ?? {
			inputTokens: 0,
			outputTokens: 0,
			totalTokens: 0,
			cacheReadTokens: 0,
			cacheWriteTokens: 0,
			thinkingTokens: 0,
			inputSpend: 0,
			cacheReadSpend: 0,
			cacheWriteSpend: 0,
			outputSpend: 0,
			totalSpend: 0,
			bucketTokens: 0,
			bucketSpend: 0
		};
		t.inputTokens += row.inputTokens ?? 0;
		t.outputTokens += row.outputTokens ?? 0;
		t.totalTokens += row.totalTokens ?? 0;
		t.cacheReadTokens += row.cacheReadTokens ?? 0;
		t.cacheWriteTokens += row.cacheWriteTokens ?? 0;
		t.thinkingTokens += row.thinkingTokens ?? 0;
		t.inputSpend += row.inputSpend ?? 0;
		t.cacheReadSpend += row.cacheReadSpend ?? 0;
		t.cacheWriteSpend += row.cacheWriteSpend ?? 0;
		t.outputSpend += row.outputSpend ?? 0;
		t.totalSpend += row.totalSpend ?? 0;
		t.bucketTokens += row.bucketTokens ?? 0;
		t.bucketSpend += row.bucketSpend ?? 0;
		byCat.set(cat, t);
	}
	const result: TimelineBucketRow[] = [];
	for (const [bucketKey, byCat] of bucketToCategoryToTotals) {
		for (const [category, totals] of byCat) {
			result.push({
				date: bucketKey,
				category,
				...totals
			});
		}
	}

	result.sort((a, b) => {
		const dateDiff = new Date(a.date).getTime() - new Date(b.date).getTime();
		if (dateDiff !== 0) return dateDiff;
		return a.category.localeCompare(b.category);
	});

	return result;
}

// tokenUsageActorKey is the key a row's usage is grouped and filtered by: the user's ID, or
// "agent:<id>" for an agent, whose rows have no user ID. It is undefined when the row has neither.
export function tokenUsageActorKey(row: TokenUsage): string | undefined {
	if (row.userID) return row.userID;
	const agentId = auditLogAgentID(row);
	return agentId ? agentActorValue(agentId) : undefined;
}

// The key that usage is grouped by, which is the actor's key, and for an agent that acted for a user also the user:
// "agent:<id>><user id>". The user is how the group reads "<agent> for <user>".
const ON_BEHALF_OF_SEPARATOR = '>';

export function tokenUsageGroupKey(row: TokenUsage): string | undefined {
	const key = tokenUsageActorKey(row);
	if (key && parseAgentActor(key) && row.onBehalfOf?.kind === 'user' && row.onBehalfOf.id) {
		return `${key}${ON_BEHALF_OF_SEPARATOR}${row.onBehalfOf.id}`;
	}
	return key;
}

// actorLabel names an actor key. An "agent:<id>" key is an agent, which is never looked up as a user.
export function actorLabel(
	users: Map<string, OrgUser>,
	key: string,
	agents?: Map<string, AgentLookup>
): string {
	const agentId = parseAgentActor(key);
	if (agentId) return m.audit_usage_agent_actor({ name: agentDisplayName(agents, agentId) });
	return withDisabledMarker(getUserDisplayName(users, key), users.get(key));
}

export function getUserLabels(
	users: Map<string, OrgUser>,
	userKeys: string[],
	agents?: Map<string, AgentLookup>
): Map<string, string> {
	// An agent that acted for a user reads "<agent> for <user>".
	const forUserLabel = (k: string) => {
		const [agentKey, userId] = k.split(ON_BEHALF_OF_SEPARATOR);
		return m.identity_access_agent_for_user({
			agent: agentDisplayName(agents, parseAgentActor(agentKey) ?? agentKey),
			user: getUserDisplayName(users, userId)
		});
	};
	const simpleLabels = new Map(
		userKeys.map((k) => [
			k,
			k.includes(ON_BEHALF_OF_SEPARATOR)
				? forUserLabel(k)
				: parseAgentActor(k)
					? actorLabel(users, k, agents)
					: getUserDisplayName(users, k)
		])
	);
	const displayCounts = new Map<string, number>();
	for (const label of simpleLabels.values()) {
		displayCounts.set(label, (displayCounts.get(label) ?? 0) + 1);
	}
	return new Map(
		userKeys.map((k) => {
			const simple = simpleLabels.get(k)!;
			if (parseAgentActor(k)) return [k, simple];
			const label =
				(displayCounts.get(simple) ?? 0) > 1 ? getUserDisplayName(users, k, () => true) : simple;
			return [k, withDisabledMarker(label, users.get(k))];
		})
	);
}

export function getAPIKeyFilterOptions(
	rows: TokenUsage[],
	users: Map<string, OrgUser>,
	agents?: Map<string, AgentLookup>
): { id: string; label: string }[] {
	const options = new Map<string, string>();
	for (const row of rows) {
		if (row.apiKeyID == null) continue;
		const id = row.apiKeyID.toString();
		if (options.has(id)) continue;

		const agentId = auditLogAgentID(row);
		const maskedIdentifier = row.userID
			? `ok1-${row.userID}-${row.apiKeyID}-*****`
			: agentId
				? agentKeyMask({ agentId, id: row.apiKeyID })
				: `API key #${row.apiKeyID}`;
		const key =
			row.apiKeyName && row.apiKeyName !== maskedIdentifier
				? `${row.apiKeyName} (${maskedIdentifier})`
				: maskedIdentifier;
		const owner = agentId
			? agentDisplayName(agents, agentId)
			: getUserDisplayName(users, row.userID ?? '');
		const label = `${key} • ${owner}`;
		options.set(id, label);
	}

	return [...options]
		.map(([id, label]) => ({ id, label }))
		.sort((a, b) => a.label.localeCompare(b.label));
}

export function modelStatLabel(id: ModelStatId): string {
	switch (id) {
		case 'total':
			return m.core_total_label();
		case 'input':
			return m.core_col_input();
		case 'output':
			return m.core_col_output();
		case 'cached-input':
			return m.audit_usage_usage_cached_input();
		case 'spend':
			return m.core_spend();
	}
}
