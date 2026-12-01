<script lang="ts">
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import {
		formatAuditLogAPIKeyName,
		auditLogAgentID,
		formatAuditLogCredentialLabel,
		getAuditLogAPIKeyMaskedKey
	} from '$lib/auditlogs';
	import { formatTokenUsageUSD } from '$lib/components/admin/token-usage/tokenUsageTimeline';
	import { VirtualPageTable } from '$lib/components/ui';
	import { m } from '$lib/i18n';
	import { type LLMAuditLog } from '$lib/services';
	import { formatAuditLogTableTimestamp } from '$lib/time';
	import { throttle } from '$lib/utils';
	import AuditLogOnBehalfOf from './AuditLogOnBehalfOf.svelte';
	import {
		guardrailOutcomeLabel,
		guardrailOutcomes as getGuardrailOutcomes
	} from './LlmAuditLogGuardrails.svelte';
	import { servedBy, wasRouted } from './LlmAuditLogRouting.svelte';
	import { GitFork, GripVertical, ShieldX } from '@lucide/svelte';
	import { tick } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		onSelectRow?: (auditLog: LLMAuditLog) => void;
		getUserDisplayName: (userID: string) => string;
		getAgentDisplayName: (agentID: string, name?: string) => string;
	}

	let { onSelectRow, getUserDisplayName, getAgentDisplayName }: Props = $props();

	let startX = 0;
	let startWidth = 0;
	let currentCell: HTMLElement | null | undefined = undefined;
	let cellHandle: HTMLElement | null | undefined = undefined;

	let headerRowElement: HTMLElement | null | undefined = $state();

	const resizeColumn = throttle((ev: PointerEvent) => {
		const diff = ev.pageX - startX;
		const minWidth = currentCell?.getAttribute('data-min-width') ?? '0ch';

		currentCell!.style.width = `max(${minWidth}, ${startWidth + diff}px)`;
	}, 1000 / 60);

	const stopResize = async () => {
		document.removeEventListener('pointermove', resizeColumn);
		document.removeEventListener('pointerup', stopResize);

		await tick();

		cellHandle?.scrollIntoView({ block: 'nearest', inline: 'center', behavior: 'smooth' });
	};

	function formatDuration(ms: number) {
		return ms ? Intl.NumberFormat().format(ms) : '';
	}

	function formatNumber(value: number) {
		return value ? Intl.NumberFormat().format(value) : '';
	}
</script>

{#snippet thResizeHandler()}
	<button
		class="resize-handle sticky right-0 ml-auto flex min-h-full cursor-col-resize items-center outline-none"
		{@attach (node) => {
			const pointerDownHandler = (ev: PointerEvent) => {
				currentCell = (ev.target as HTMLElement).closest('th');
				if (!currentCell) return;

				cellHandle = ev.currentTarget as typeof cellHandle;

				startX = ev.pageX;
				startWidth = currentCell.clientWidth;

				document.addEventListener('pointermove', resizeColumn);
				document.addEventListener('pointerup', stopResize);
			};

			node.addEventListener('pointerdown', pointerDownHandler);

			return () => {
				node.removeEventListener('pointerdown', pointerDownHandler);
			};
		}}
	>
		<GripVertical class="w-3" />
	</button>
{/snippet}

{#snippet tdResizeHandler()}
	<button
		class="resize-handle ml-auto flex min-h-full cursor-col-resize items-center opacity-0 outline-none group-hover:opacity-100"
		onclick={(ev) => ev.stopPropagation()}
		{@attach (node) => {
			const pointerDownHandler = (ev: PointerEvent) => {
				const td = (ev.target as HTMLElement).closest('td');
				if (!td) return;

				cellHandle = ev.currentTarget as typeof cellHandle;

				const row = td.closest('tr');
				if (!row) return;

				const index = Array.from(row.children).indexOf(td);

				currentCell = headerRowElement?.children.item(index) as typeof currentCell;
				if (!currentCell) return;

				startX = ev.pageX;
				startWidth = currentCell.clientWidth;

				document.addEventListener('pointermove', resizeColumn);
				document.addEventListener('pointerup', stopResize);
			};

			node.addEventListener('pointerdown', pointerDownHandler);

			return () => {
				node.removeEventListener('pointerdown', pointerDownHandler);
			};
		}}
	>
		<GripVertical class="w-3" />
	</button>
{/snippet}

{#snippet th(content: string, { class: klass = '', minWidth = '0ch' } = {})}
	<th
		class={twMerge(
			'dark:bg-base-200 bg-base-300 text-muted-content box-content w-[24ch] truncate text-left text-xs font-medium tracking-wider uppercase',
			klass
		)}
		data-min-width={minWidth}
	>
		<div class="box-content flex h-full px-6">
			<div class=" self-center py-3 text-nowrap">{content}</div>
			{@render thResizeHandler()}
		</div>
	</th>
{/snippet}

{#snippet td(content: string | number | boolean | null | undefined)}
	<td class="text-sm whitespace-nowrap">
		<div class="box-content flex h-full px-6">
			<div class="flex-1 truncate py-4">
				{content}
			</div>
			{@render tdResizeHandler()}
		</div>
	</td>
{/snippet}

{#snippet onBehalfOfCell(userName: string | undefined)}
	<td class="text-sm whitespace-nowrap">
		<div class="box-content flex h-full px-6">
			<div class="flex-1 truncate py-4">
				<AuditLogOnBehalfOf {userName} />
			</div>
			{@render tdResizeHandler()}
		</div>
	</td>
{/snippet}

{#snippet twoLine(
	primary: string | number | undefined,
	secondary?: string | number,
	agent?: boolean
)}
	<td class="text-sm whitespace-nowrap">
		<div class="box-content flex h-full px-6">
			<div class="flex min-w-0 flex-1 flex-col justify-center py-2 leading-tight">
				<div class="truncate">{primary ?? '—'}</div>
				{#if secondary !== undefined && secondary !== ''}
					<div class="text-muted-content mt-1 flex items-center gap-1 text-xs">
						<span class="truncate">{secondary}</span>
						{#if agent}
							<span class="badge badge-ghost badge-xs whitespace-nowrap"
								>{m.audit_usage_agent()}</span
							>
						{/if}
					</div>
				{/if}
			</div>
			{@render tdResizeHandler()}
		</div>
	</td>
{/snippet}

{#snippet timestampCell(timestamp: string, log: LLMAuditLog)}
	{@const guardrailOutcomes = getGuardrailOutcomes(log.guardrailFindings)}
	<td class="text-sm whitespace-nowrap">
		<div class="box-content flex h-full px-6">
			<div class="flex min-w-0 flex-1 items-center gap-2 py-4">
				<span class="truncate">{timestamp}</span>
				{#if guardrailOutcomes.length}
					{@const label = m.audit_usage_audit_logs_model_guardrails_acted({
						outcomes: guardrailOutcomes.map(guardrailOutcomeLabel).join(', ')
					})}
					<span
						class={twMerge(
							'inline-flex shrink-0',
							guardrailOutcomes[0] === 'blocked' || guardrailOutcomes[0] === 'error'
								? 'text-error'
								: guardrailOutcomes[0] === 'redacted'
									? 'text-warning'
									: 'text-muted-content'
						)}
						role="img"
						aria-label={label}
						use:tooltip={{ text: label }}
					>
						<ShieldX class="size-4" />
					</span>
				{/if}
			</div>
			{@render tdResizeHandler()}
		</div>
	</td>
{/snippet}

{#snippet modelCell(log: LLMAuditLog)}
	{@const routed = wasRouted(log)}
	<td class="text-sm whitespace-nowrap">
		<div class="box-content flex h-full px-6">
			<div class="flex min-w-0 flex-1 flex-col justify-center py-2 leading-tight">
				<div class="flex min-w-0 items-center gap-1.5">
					<span class="truncate">{log.targetModel}</span>
					{#if routed}
						{@const label = m.audit_usage_audit_logs_model_routed_tooltip({
							requested: log.targetModel,
							served: servedBy(log)
						})}
						<span
							class="text-primary inline-flex shrink-0"
							role="img"
							aria-label={label}
							use:tooltip={{ text: label }}
						>
							<GitFork class="size-3.5" />
						</span>
					{/if}
				</div>
				{#if routed || log.fallback}
					<div class="text-muted-content mt-1 truncate text-xs">
						{routed ? `→ ${servedBy(log)}` : ''}
						{#if log.fallback}
							<span class="bg-warning/15 text-warning ml-1 rounded-full px-1.5 py-0.5 text-[10px]">
								{m.audit_usage_audit_logs_model_fallback()}
							</span>
						{/if}
					</div>
				{/if}
			</div>
			{@render tdResizeHandler()}
		</div>
	</td>
{/snippet}

<!-- Data Table -->
<div>
	<div
		class="dark:bg-base-300 bg-base-100 flex w-full min-w-full flex-1 divide-y divide-gray-200 rounded-lg border border-transparent shadow-sm"
	>
		<VirtualPageTable class={twMerge('w-full flex-1 table-fixed border-collapse border-spacing-0')}>
			{#snippet header()}
				<thead>
					<tr bind:this={headerRowElement}>
						{@render th(m.core_col_timestamp(), { class: 'w-[28ch]', minWidth: '28ch' })}
						{@render th(m.audit_usage_audit_logs_actor(), { class: 'w-[28ch]', minWidth: '24ch' })}
						{@render th(m.audit_usage_audit_logs_on_behalf_of(), {
							class: 'w-[20ch]',
							minWidth: '14ch'
						})}
						{@render th(m.core_col_provider(), {
							class: 'w-[18ch]',
							minWidth: '18ch'
						})}
						{@render th(m.audit_usage_audit_logs_model(), { class: 'w-[28ch]', minWidth: '28ch' })}
						{@render th(m.core_status(), { class: 'w-[16ch]', minWidth: '16ch' })}
						{@render th(m.core_col_input(), { class: 'w-[18ch]', minWidth: '18ch' })}
						{@render th(m.core_col_output(), { class: 'w-[18ch]', minWidth: '18ch' })}
						{@render th(m.audit_usage_audit_logs_model_col_spend(), {
							class: 'w-[16ch]',
							minWidth: '14ch'
						})}
						{@render th(m.audit_usage_audit_logs_user_agent(), {
							class: 'w-[28ch]',
							minWidth: '28ch'
						})}
						{@render th(m.audit_usage_audit_logs_model_col_session(), {
							class: 'w-[28ch]',
							minWidth: '28ch'
						})}
						{@render th(m.audit_usage_audit_logs_duration_ms(), {
							class: 'w-[22ch]',
							minWidth: '18ch'
						})}
						{@render th(m.audit_usage_audit_logs_model_col_ip_address(), {
							class: 'w-[22ch]',
							minWidth: '22ch'
						})}
					</tr>
				</thead>
			{/snippet}

			{#snippet children({ items }: { items: { index: number; data: LLMAuditLog }[] })}
				{#each items as item (item.data.id)}
					{@const d = item.data}
					{@const agentId = auditLogAgentID(d)}
					{@const actor = agentId
						? getAgentDisplayName(agentId, d.agentDisplayName)
						: getUserDisplayName(d.userID)}
					{@const apiKey = formatAuditLogAPIKeyName(
						d.apiKeyName ?? '',
						getAuditLogAPIKeyMaskedKey(d.userID, d.apiKeyID, agentId)
					)}
					{@const apiKeyLabel = formatAuditLogCredentialLabel(
						apiKey,
						apiKey ? d.apiKeyRevoked === true : false
					)}
					<tr
						class={twMerge(
							'group m-0 h-14 text-sm leading-0 text-[0] transition-colors duration-300',
							onSelectRow && 'hover:bg-base-200 dark:hover:bg-base-400 cursor-pointer'
						)}
						onclick={() => onSelectRow?.(d)}
					>
						{@render timestampCell(formatAuditLogTableTimestamp(d.createdAt), d)}
						{#if apiKey}
							{@render twoLine(apiKeyLabel, actor, Boolean(agentId))}
						{:else if agentId}
							{@render twoLine(actor, m.audit_usage_agent())}
						{:else}
							{@render twoLine(actor)}
						{/if}
						<!-- The user an agent acted on behalf of has a column of their own; the agent itself is the actor. -->
						{@render onBehalfOfCell(
							agentId && d.onBehalfOf?.kind === 'user' && d.onBehalfOf.id
								? getUserDisplayName(d.onBehalfOf.id)
								: undefined
						)}
						{@render td(d.servedProvider || d.modelProvider)}
						{@render modelCell(d)}
						{@render td(d.responseStatus || '')}
						{@render td(formatNumber(d.inputTokens))}
						{@render td(formatNumber(d.outputTokens))}
						{@render td(d.spend ? formatTokenUsageUSD(d.spend) : '')}
						{@render td(d.userAgent)}
						{@render td(d.clientSessionID)}
						{@render td(formatDuration(d.duration))}
						{@render td(d.clientIP)}
					</tr>
				{/each}
			{/snippet}
		</VirtualPageTable>
	</div>
</div>
