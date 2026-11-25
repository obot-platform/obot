<script lang="ts" module>
	export type RoutingTarget = {
		provider: string;
		model: string;
		weight: number;
		ttft: number | null;
		keyID?: string | null;
	};
	export type RoutingFallback = { provider: string; model: string };
	export type RoutingDraft = {
		name: string;
		description: string;
		priority: number;
		cel: string;
		targets: RoutingTarget[];
		fallbacks: RoutingFallback[];
	};
</script>

<script lang="ts">
	import InfoTooltip from '$lib/components/InfoTooltip.svelte';
	import Select from '$lib/components/Select.svelte';
	import FieldError from '$lib/components/form/FieldError.svelte';
	import RequiredMark from '$lib/components/form/RequiredMark.svelte';
	import type { FieldProps, FieldView } from '$lib/components/form/defineForm';
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import { m } from '$lib/i18n';
	import { providerLabel } from '$lib/services/llm-gateway/providers';
	import { getRoutingFormContext } from './routingFormContext';
	import { Plus, Trash2 } from '@lucide/svelte';

	type Props = FieldProps<unknown> & { field: FieldView };

	const SAME_PROVIDER = '__same__';
	const MAX_TTFT_SECONDS = 300;

	let { root, validation, readonly }: Props = $props();

	let draft = $derived(root as RoutingDraft);
	const ctx = getRoutingFormContext();
	let providerOptions = $derived(
		ctx.providers.map((provider) => ({ id: provider.name, label: providerLabel(provider.name) }))
	);
	let targetProviderOptions = $derived([
		{ id: SAME_PROVIDER, label: m.models_routing_same_provider() },
		...providerOptions
	]);
	let weightSum = $derived(
		draft.targets.reduce((sum, target) => sum + Number(target.weight || 0), 0)
	);
	let weightsValid = $derived(Math.abs(weightSum - 1) < 0.0001);
	const hasTTFT = (target: RoutingTarget) => target.ttft !== null && String(target.ttft) !== '';
	const rowTTFTValid = (target: RoutingTarget) => {
		if (!hasTTFT(target)) return true;
		const ms = Math.round(Number(target.ttft) * 1000);
		return ms >= 1 && ms <= MAX_TTFT_SECONDS * 1000;
	};
	let ttftValid = $derived(draft.targets.every(rowTTFTValid));
	let locked = $derived(readonly || ctx.readonly);
</script>

<div class="paper gap-6 p-4">
	<div class="flex flex-col gap-2" data-invalid={validation.has('targets') ? '' : undefined}>
		<span class="text-sm font-medium" class:text-error={validation.has('targets')}
			>{m.models_routing_route_to()}
			<RequiredMark invalid={validation.has('targets')} /></span
		>
		<FieldError id="rule-targets" message={validation.message('targets')} />
		<div class="text-muted-content hidden items-end gap-2 text-xs lg:flex" aria-hidden="true">
			<span class="w-48">{m.core_col_provider()}</span>
			<span class="min-w-48 flex-1">{m.models_routing_model()}</span>
			<span class="flex w-24 flex-col">
				{m.models_routing_col_weight()}
				<span class={weightsValid ? '' : 'text-error'}>
					{m.models_routing_weights_total({ sum: weightSum.toFixed(2) })}
				</span>
			</span>
			<span class="flex w-36 items-center gap-1">
				{m.models_routing_col_ttft()}
				<InfoTooltip text={m.models_routing_ttft_help()} />
			</span>
			<span class="w-10 shrink-0"></span>
		</div>
		{#each draft.targets as target, i (i)}
			<div class="flex flex-wrap items-center gap-2">
				<Select
					id={`target-provider-${i}`}
					class="bg-base-200 dark:bg-base-200 dark:border-base-400 border border-transparent shadow-inner"
					classes={{ root: 'w-48' }}
					placeholder={m.models_routing_target_provider()}
					options={targetProviderOptions}
					selected={target.provider || SAME_PROVIDER}
					disabled={locked}
					onSelect={(option) => (target.provider = option.id === SAME_PROVIDER ? '' : option.id)}
				/>
				<input
					id={`target-model-${i}`}
					class="text-input-filled min-w-48 flex-1"
					placeholder={m.models_routing_target_model_placeholder()}
					bind:value={target.model}
					aria-label={m.models_routing_target_model()}
					disabled={locked}
				/>
				<input
					type="number"
					min="0"
					max="1"
					step="0.05"
					class="text-input-filled w-24"
					class:error={validation.has('weights')}
					{...validation.attrs('weights', `target-weight-${i}`)}
					bind:value={target.weight}
					aria-label={m.models_routing_target_weight()}
					disabled={locked}
				/>
				<input
					type="number"
					min="0.001"
					max={MAX_TTFT_SECONDS}
					step="any"
					class="text-input-filled w-36"
					class:error={validation.has(`ttft.${i}`)}
					{...validation.attrs(`ttft.${i}`, `target-ttft-${i}`)}
					placeholder={m.models_routing_ttft_placeholder()}
					title={m.models_routing_ttft_title()}
					bind:value={target.ttft}
					aria-label={m.models_routing_ttft_label()}
					disabled={locked}
				/>
				{#if !locked}
					<IconButton
						variant="danger"
						tooltip={{ text: m.core_remove() }}
						onclick={() => {
							draft.targets.splice(i, 1);
							validation.removeIndexed('ttft', i);
						}}
					>
						<Trash2 class="size-4" />
					</IconButton>
				{/if}
			</div>
		{/each}
		{#if !weightsValid}
			<span class="text-error text-xs">
				{m.models_routing_weights_sum({ sum: weightSum.toFixed(2) })}
			</span>
		{/if}
		{#if !ttftValid}
			<span class="text-error text-xs">
				{m.models_routing_ttft_invalid({ max: MAX_TTFT_SECONDS })}
			</span>
		{/if}
		{#if !locked}
			<div class="flex justify-end">
				<button
					type="button"
					class="btn btn-secondary btn-sm flex w-fit items-center gap-1"
					onclick={() =>
						draft.targets.push({
							provider: ctx.providers[0]?.name ?? '',
							model: '',
							weight: 0,
							ttft: null
						})}
				>
					<Plus class="size-3" />
					{m.models_routing_add_target()}
				</button>
			</div>
		{/if}
	</div>

	<div class="flex flex-col gap-2">
		<span class="text-sm font-medium">{m.models_routing_fallbacks()}</span>
		<span class="text-muted-content text-xs">{m.models_routing_fallbacks_help()}</span>
		{#if ttftValid && draft.fallbacks.length === 0 && draft.targets.some(hasTTFT)}
			<span class="text-warning text-xs">
				{m.models_routing_ttft_needs_fallback()}
			</span>
		{/if}
		{#each draft.fallbacks as fallback, i (i)}
			<div class="flex flex-wrap items-center gap-2">
				<Select
					id={`fallback-provider-${i}`}
					class="bg-base-200 dark:bg-base-200 dark:border-base-400 border border-transparent shadow-inner"
					classes={{ root: 'w-48' }}
					placeholder={m.models_routing_fallback_provider()}
					options={providerOptions}
					selected={fallback.provider}
					disabled={locked}
					onSelect={(option) => (fallback.provider = option.id)}
				/>
				<input
					class="text-input-filled min-w-48 flex-1"
					placeholder={m.models_routing_model()}
					bind:value={fallback.model}
					aria-label={m.models_routing_fallback_model()}
					disabled={locked}
				/>
				{#if !locked}
					<IconButton
						variant="danger"
						tooltip={{ text: m.core_remove() }}
						onclick={() => draft.fallbacks.splice(i, 1)}
					>
						<Trash2 class="size-4" />
					</IconButton>
				{/if}
			</div>
		{/each}
		{#if !locked}
			<div class="flex justify-end">
				<button
					type="button"
					class="btn btn-secondary btn-sm flex w-fit items-center gap-1"
					onclick={() =>
						draft.fallbacks.push({ provider: ctx.providers[0]?.name ?? '', model: '' })}
				>
					<Plus class="size-3" />
					{m.models_routing_add_fallback()}
				</button>
			</div>
		{/if}
	</div>
</div>
