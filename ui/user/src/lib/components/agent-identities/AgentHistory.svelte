<script lang="ts">
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { AgentIdentitiesService } from '$lib/services';
	import type { AdminAuditEvent } from '$lib/services/agent-identities/types';
	import { formatTimeAgo } from '$lib/time';
	import { untrack } from 'svelte';

	interface Props {
		agentId: string;
		// Changes when the agent or its keys do, so the history is read again.
		refreshKey?: unknown;
	}

	let { agentId, refreshKey }: Props = $props();

	const LIMIT = 100;

	let events = $state<AdminAuditEvent[]>([]);
	let total = $state(0);
	let loading = $state(true);
	let failed = $state(false);

	type Result = { items: AdminAuditEvent[]; total: number };

	function list(query: {
		resourceKind: string;
		resourceId?: string;
		parentId?: string;
	}): Promise<Result> {
		return AgentIdentitiesService.listAdminAuditEvents({ ...query, limit: LIMIT }).then((page) => ({
			items: page.items ?? [],
			total: page.total
		}));
	}

	// The agent's own events, and those of what it holds: its keys, its delegations and its requests
	// to act for users, which name the agent as their parent. Only agents' keys are audited, so a
	// parent ID never names a user here.
	async function load() {
		try {
			const results = await Promise.all([
				list({ resourceKind: 'agent', resourceId: agentId }),
				list({
					resourceKind: 'apiKey,agentDelegation,agentDelegationRequest',
					parentId: agentId
				})
			]);
			// Each list holds only its newest events. Below the oldest event of a list that has more, that
			// list's older events are missing, so another list's events there would hide a gap: only the
			// events newer than every such cutoff are shown, which are all the events of that time.
			const cutoff = Math.max(
				...results
					.filter((result) => result.total > result.items.length && result.items.length > 0)
					.map((result) => Math.min(...result.items.map((event) => Date.parse(event.createdAt))))
			);
			events = results
				.flatMap((result) => result.items)
				.filter((event) => Date.parse(event.createdAt) >= cutoff)
				.sort((a, b) => b.createdAt.localeCompare(a.createdAt));
			total = results.reduce((sum, result) => sum + result.total, 0);
			failed = false;
		} catch {
			failed = true;
		} finally {
			loading = false;
		}
	}

	$effect(() => {
		void refreshKey;
		untrack(load);
	});

	const actionLabels: Record<string, string> = {
		'agent.create': m.identity_access_agents_history_agent_create(),
		'agent.update': m.identity_access_agents_history_agent_update(),
		'agent.disable': m.identity_access_agents_history_agent_disable(),
		'agent.enable': m.identity_access_agents_history_agent_enable(),
		'agent.delete': m.identity_access_agents_history_agent_delete(),
		'agent.key.create': m.identity_access_agents_history_key_create(),
		'agent.key.revoke': m.identity_access_agents_history_key_revoke(),
		'agent.delegation_request.create': m.identity_access_agents_history_delegation_request_create(),
		'agent.delegation.approve': m.identity_access_agents_history_delegation_approve(),
		'agent.delegation.revoke': m.identity_access_agents_history_delegation_revoke()
	};

	function actionLabel(event: AdminAuditEvent): string {
		// A redeem is recorded whether or not the code was accepted; details.redeemed says which.
		if (event.action === 'agent.delegation_request.redeem') {
			return event.details?.redeemed === true
				? m.identity_access_agents_history_delegation_request_redeem()
				: m.identity_access_agents_history_delegation_request_refused();
		}
		return actionLabels[event.action] ?? event.action;
	}

	function actorLabel(event: AdminAuditEvent): string {
		if (event.actor.actorType === 'system') return m.audit_usage_exports_admin_actor_system();
		return event.actor.displayName || event.actor.id || m.core_unknown();
	}
</script>

<section class="paper flex flex-col gap-2 p-4" aria-labelledby="agent-history-title">
	<h2 id="agent-history-title" class="text-lg font-semibold">
		{m.identity_access_agents_history_title()}
	</h2>
	{#if loading}
		<Loading class="size-5" />
	{:else if failed}
		<p class="text-error text-sm" role="alert">{m.identity_access_agents_history_failed()}</p>
	{:else if events.length === 0}
		<p class="text-muted-content text-sm">{m.identity_access_agents_history_none()}</p>
	{:else}
		<ul class="flex flex-col gap-1">
			{#each events as event (event.id)}
				<li
					class="bg-base-200 flex flex-wrap items-center justify-between gap-2 rounded-lg px-3 py-2 text-sm"
				>
					<span>{actionLabel(event)}</span>
					<span class="text-muted-content text-xs">
						{actorLabel(event)} · {formatTimeAgo(event.createdAt).relativeTime}
					</span>
				</li>
			{/each}
		</ul>
		{#if total > events.length}
			<p class="text-muted-content text-xs">
				{m.identity_access_agents_history_truncated({ shown: events.length, total })}
			</p>
		{/if}
	{/if}
</section>
