<script lang="ts" module>
	import { m } from '$lib/i18n';
	import type { WebhookStatus } from '$lib/services';

	export function filterStageLabel(type: string | undefined) {
		switch (type) {
			case 'authorization':
				return m.audit_usage_audit_logs_filter_stage_authorization();
			case 'request':
				return m.audit_usage_audit_logs_filter_stage_request();
			case 'response':
				return m.audit_usage_audit_logs_filter_stage_response();
			default:
				return type ?? '';
		}
	}

	export function filterStatusLabel(status: string | undefined) {
		switch (status) {
			case 'allow':
				return m.audit_usage_audit_logs_filter_status_allow();
			case 'deny':
				return m.audit_usage_audit_logs_filter_status_deny();
			case 'error':
				return m.audit_usage_audit_logs_filter_status_error();
			case 'ok':
				return m.audit_usage_audit_logs_filter_status_ok();
			case 'mutated':
				return m.audit_usage_audit_logs_filter_status_mutated();
			case 'rejected':
				return m.audit_usage_audit_logs_filter_status_rejected();
			default:
				return status ?? '';
		}
	}

	export function filterStatusClass(status: string | undefined) {
		switch (status) {
			case 'deny':
			case 'rejected':
			case 'error':
				return 'bg-error/15 text-error';
			case 'mutated':
				return 'bg-warning/15 text-warning';
			default:
				return 'bg-base-300 text-base-content';
		}
	}
</script>

<script lang="ts">
	import { twMerge } from 'tailwind-merge';

	interface Props {
		statuses: WebhookStatus[];
	}

	let { statuses }: Props = $props();
</script>

<section class="flex flex-col gap-0.5" aria-label={m.audit_usage_audit_logs_filters()}>
	<p class="text-base font-semibold">{m.audit_usage_audit_logs_filters()}</p>
	<p class="text-muted-content mb-2 text-xs font-light">
		{m.audit_usage_audit_logs_filters_description()}
	</p>
	<ul class="flex flex-col gap-2">
		{#each statuses as status, i (i)}
			<li class="bg-base-100 dark:bg-base-300 flex flex-col gap-1 rounded-md p-3 text-sm">
				<div class="flex flex-wrap items-center gap-2">
					{#if status.status}
						<span
							class={twMerge(
								'rounded-full px-2 py-0.5 text-xs font-medium',
								filterStatusClass(status.status)
							)}
						>
							{filterStatusLabel(status.status)}
						</span>
					{/if}
					<!-- Fall back to the filter ID for an entry without a display name. -->
					<span class="font-medium wrap-break-word">{status.name || status.filterID}</span>
					<span class="text-muted-content text-xs">{filterStageLabel(status.type)}</span>
					{#if status.durationMs}
						<span class="text-muted-content text-xs">
							{m.audit_usage_audit_logs_filter_duration_ms({ ms: status.durationMs })}
						</span>
					{/if}
				</div>
				{#if status.message}
					<p class="text-xs font-light wrap-break-word">{status.message}</p>
				{/if}
				{#if status.reasonAdmin}
					<p class="text-xs font-light wrap-break-word">
						<span class="font-medium">{m.audit_usage_audit_logs_filter_admin_reason()}:</span>
						{status.reasonAdmin}
					</p>
				{/if}
				{#if status.name && status.filterID && status.filterID !== status.name}
					<p class="text-muted-content text-xs font-light wrap-break-word">
						<span class="font-medium">{m.audit_usage_audit_logs_filter_id()}:</span>
						{status.filterID}
					</p>
				{/if}
			</li>
		{/each}
	</ul>
</section>
