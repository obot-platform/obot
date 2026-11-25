<script lang="ts">
	import type { FieldProps, FieldView } from '$lib/components/form/defineForm';
	import StringField from '$lib/components/form/fields/StringField.svelte';
	import { m } from '$lib/i18n';

	type Props = FieldProps<unknown> & { field: FieldView };

	let props: Props = $props();

	const celVariables = [
		{ name: 'model', description: m.models_routing_var_model() },
		{ name: 'provider', description: m.models_routing_var_provider() },
		{ name: 'headers', description: m.models_routing_var_headers() },
		{ name: 'request_type', description: m.models_routing_var_request_type() }
	];
	const celExample = 'provider == "openai" && headers["x-tier"] == "premium"';
</script>

<div class="paper gap-6 p-4">
	<div class="flex flex-col gap-1 md:col-span-3">
		<StringField {...props} />
		<div class="alert bg-primary/10 border-primary/50 text-xs">
			<div class="flex flex-col gap-0.5">
				{#each celVariables as v (v.name)}
					<div class="mb-2 grid grid-cols-4 gap-0 md:mb-0 md:gap-8">
						<code class="text-base-content col-span-4 md:col-span-1">{v.name}</code>
						<span class="col-span-4 md:col-span-3">{v.description}</span>
					</div>
				{/each}
				<span class="text-muted-content mt-4 text-xs">
					{m.models_routing_cel_example()} <code class="text-base-content">{celExample}</code>
				</span>
				<span class="text-muted-content text-xs">
					{m.models_routing_evaluation_order()}
				</span>
			</div>
		</div>
	</div>
</div>
