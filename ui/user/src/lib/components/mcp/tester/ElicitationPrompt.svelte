<script lang="ts">
	import { m } from '$lib/i18n';
	import { toInlineHTMLFromMarkdown } from '$lib/markdown';
	import type { MCPTesterSession } from '$lib/services/mcp/tester.svelte';
	import JsonSchemaForm from './JsonSchemaForm.svelte';
	import { initialElicitationValue, withTitledEnums, type JSONSchema } from './json-schema';
	import { Check, X } from '@lucide/svelte';
	import type { ElicitResult } from '@modelcontextprotocol/sdk/types.js';

	interface Props {
		session: MCPTesterSession;
		serverName: string;
	}

	let { session, serverName }: Props = $props();
	let request = $derived(session.activeElicitation);
	let content = $state<Record<string, unknown>>();
</script>

{#if request}
	<section
		class="border-warning/50 dark:border-warning/40 bg-base-100 dark:bg-base-200 max-h-[60%] min-h-0 shrink-0 overflow-y-auto rounded-lg border p-4 shadow-sm"
		aria-label={m.mcps_tester_input_requested({ name: serverName })}
	>
		<h3 class="font-semibold">{m.mcps_tester_input_requested({ name: serverName })}</h3>
		<p class="mt-1 text-xs text-muted-content">
			{m.mcps_tester_elicitation_description({ name: serverName })}
		</p>
		<p class="mt-3 text-sm whitespace-pre-wrap wrap-break-word">
			<!-- eslint-disable-next-line svelte/no-at-html-tags -- the inline markdown helper sanitizes untrusted server text -->
			{@html toInlineHTMLFromMarkdown(request.message)}
		</p>

		{#key request.id}
			<div class="mt-3">
				<JsonSchemaForm
					schema={withTitledEnums(request.requestedSchema as JSONSchema)}
					initialValue={initialElicitationValue(request.requestedSchema as JSONSchema)}
					onvalidchange={(value) => (content = value)}
				/>
			</div>
		{/key}

		<div class="mt-3 flex flex-wrap gap-2">
			<button
				type="button"
				class="btn btn-primary btn-sm"
				disabled={!content}
				onclick={() =>
					session.respondToElicitation(request.id, {
						action: 'accept',
						// Validated against requestedSchema, whose fields are the primitives ElicitResult allows.
						content: content as ElicitResult['content']
					})}
			>
				<Check class="size-4" aria-hidden="true" />
				{m.mcps_tester_elicitation_submit()}
			</button>
			<button
				type="button"
				class="btn btn-secondary btn-sm"
				onclick={() => session.respondToElicitation(request.id, { action: 'decline' })}
			>
				<X class="size-4" aria-hidden="true" />
				{m.mcps_tester_elicitation_decline()}
			</button>
			<button
				type="button"
				class="btn btn-ghost btn-sm"
				onclick={() => session.respondToElicitation(request.id, { action: 'cancel' })}
			>
				{m.common_cancel()}
			</button>
		</div>
	</section>
{/if}
