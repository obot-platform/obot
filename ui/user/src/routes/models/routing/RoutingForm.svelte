<script lang="ts">
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import Confirm from '$lib/components/Confirm.svelte';
	import Skeleton from '$lib/components/Skeleton.svelte';
	import Form from '$lib/components/form/Form.svelte';
	import {
		defineForm,
		fieldComponent,
		group,
		header,
		numberField,
		relationField,
		slot,
		stringField
	} from '$lib/components/form/defineForm';
	import { FORM_PARENT_ROUTES } from '$lib/constants';
	import { completeSave, formOutcome, type FormValidation } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import {
		createRoutingRule,
		deleteRoutingRule,
		listProviders,
		parseFallback,
		updateRoutingRule,
		type Provider,
		type RoutingRule
	} from '$lib/services/llm-gateway/gateway';
	import { goto } from '$lib/url';
	import RoutingExpression from './RoutingExpression.svelte';
	import RoutingTargets, { type RoutingDraft, type RoutingTarget } from './RoutingTargets.svelte';
	import { setRoutingFormContext } from './routingFormContext';
	import { onMount, untrack } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		rule?: RoutingRule;
		readonly?: boolean;
		onCreate?: (rule?: RoutingRule) => void;
		onUpdate?: (rule?: RoutingRule) => void;
		// Cancel only. Save stays on the form and reports success itself.
		onCancel?: () => void;
	}

	let { rule, readonly = false, onCreate, onUpdate, onCancel }: Props = $props();
	let savedName = $state(untrack(() => rule?.name ?? ''));

	// The gateway caps a target's time to first token timeout at 300 seconds.
	const MAX_TTFT_SECONDS = 300;

	let providers = $state<Provider[]>([]);
	let loading = $state(true);
	let draft = $state<RoutingDraft>({
		name: '',
		description: '',
		priority: 0,
		cel: '',
		targets: [],
		fallbacks: []
	});
	let enabled = $state(true);
	let saving = $state(false);
	let deleting = $state(false);
	let error = $state('');

	let weightSum = $derived(
		draft.targets.reduce((sum, target) => sum + Number(target.weight || 0), 0)
	);
	let weightsValid = $derived(Math.abs(weightSum - 1) < 0.0001);
	const hasTTFT = (target: RoutingTarget) => target.ttft !== null && String(target.ttft) !== '';
	const ttftMs = (target: RoutingTarget) => Math.round(Number(target.ttft) * 1000);
	const rowTTFTValid = (target: RoutingTarget) =>
		!hasTTFT(target) || (ttftMs(target) >= 1 && ttftMs(target) <= MAX_TTFT_SECONDS * 1000);

	function apply(source: RoutingRule | undefined, defaultProvider: string) {
		draft.name = source?.name ?? '';
		draft.description = source?.description ?? '';
		enabled = source?.enabled ?? true;
		draft.cel = source?.cel_expression ?? 'model == "gpt-4o"';
		draft.priority = source?.priority ?? 0;
		draft.targets = (source?.targets ?? [{ provider: defaultProvider, model: '', weight: 1 }]).map(
			(target) => ({
				provider: target.provider ?? '',
				model: target.model ?? '',
				weight: target.weight,
				ttft: target.ttft_timeout_ms ? target.ttft_timeout_ms / 1000 : null,
				keyID: target.key_id
			})
		);
		draft.fallbacks = (source?.fallbacks ?? []).map(parseFallback);
	}

	function errorMessage(e: unknown) {
		const msg = e instanceof Error ? e.message : String(e);
		return /"message":"([^"]+)"/.exec(msg)?.[1] ?? msg;
	}

	onMount(async () => {
		try {
			providers = await listProviders();
		} catch (e) {
			error = errorMessage(e);
		} finally {
			apply(rule, providers[0]?.name ?? '');
			loading = false;
		}
	});

	async function remove() {
		const id = rule?.id;
		if (!id) return;
		saving = true;
		error = '';
		try {
			await deleteRoutingRule(id, { dontLogErrors: true });
			deleting = false;
			close();
		} catch (e) {
			error = errorMessage(e);
			deleting = false;
		} finally {
			saving = false;
		}
	}

	function close() {
		if (onCancel) onCancel();
		else goto(FORM_PARENT_ROUTES.routing, { replaceState: true });
	}

	async function save(validation: FormValidation<string>) {
		saving = true;
		error = '';
		try {
			const body: RoutingRule = {
				name: draft.name.trim(),
				description: draft.description,
				enabled,
				cel_expression: draft.cel.trim(),
				priority: Number(draft.priority),
				scope: 'global',
				targets: draft.targets.map((target) => ({
					provider: target.provider || null,
					model: target.model.trim() || null,
					weight: Number(target.weight),
					...(target.keyID ? { key_id: target.keyID } : {}),
					...(hasTTFT(target) ? { ttft_timeout_ms: ttftMs(target) } : {})
				})),
				fallbacks: draft.fallbacks.filter((fallback) => fallback.provider && fallback.model.trim())
			};
			const id = rule?.id;
			const saved = id
				? await updateRoutingRule(id, body, { dontLogErrors: true })
				: await createRoutingRule(body, { dontLogErrors: true });
			validation.reset();
			savedName = saved.name || body.name;
			const outcome = formOutcome(savedName, saved.id ?? '');
			if (id) {
				await completeSave({ created: false, message: outcome.updated });
				onUpdate?.(saved);
			} else if (onCreate) {
				onCreate(saved);
			} else {
				await completeSave({
					created: true,
					message: outcome.created,
					href: `/models/routing/${encodeURIComponent(saved.id ?? '')}`
				});
			}
		} catch (e) {
			error = errorMessage(e);
		} finally {
			saving = false;
		}
	}

	function sectionErrors(value: RoutingDraft): Record<string, string | true> {
		const errors: Record<string, string | true> = {};
		if (value.targets.length > 0 && !weightsValid) errors.weights = true;
		value.targets.forEach((target, index) => {
			if (!rowTTFTValid(target)) errors[`ttft.${index}`] = true;
		});
		return errors;
	}

	setRoutingFormContext({
		get providers() {
			return providers;
		},
		get readonly() {
			return readonly;
		}
	});

	const layout = defineForm<RoutingDraft>([
		header({
			title: () => savedName,
			when: () => !!rule?.id,
			onDelete: () => (deleting = true),
			deleteLabel: () => m.models_routing_delete_rule(),
			deleteDisabled: () => saving
		}),
		group({
			children: [
				group({
					columns: 3,
					children: [
						stringField('name', {
							label: () => m.core_name(),
							required: true,
							domId: 'rule-name',
							class: 'gap-1 md:col-span-2'
						}),
						numberField('priority', {
							label: () => m.models_routing_priority(),
							domId: 'rule-priority',
							hint: () => m.models_routing_priority_help(),
							hintId: 'rule-priority-help',
							class: 'gap-1'
						}),
						stringField('description', {
							label: () => m.core_description(),
							domId: 'rule-description',
							class: 'gap-1 md:col-span-3'
						})
					]
				})
			]
		}),
		stringField('cel', {
			label: () => m.models_routing_when_cel(),
			required: true,
			domId: 'rule-cel',
			class: 'gap-1',
			monospace: true,
			component: fieldComponent(RoutingExpression),
			validate: (value) => (value.trim() ? undefined : m.models_routing_expression_required())
		}),
		relationField('targets', {
			columns: [],
			resolveRows: () => [],
			addLabel: () => m.models_routing_add_target(),
			emptyMessage: () => m.core_at_least_one({ type: m.core_noun_target() }),
			component: fieldComponent(RoutingTargets),
			validate: (rows) =>
				rows.length === 0 ? m.core_at_least_one({ type: m.core_noun_target() }) : undefined
		}),
		slot({ id: 'error' })
	]);
</script>

{#if loading}
	<Skeleton type="list" count={8} />
{:else}
	<Form
		label={rule?.id ? m.models_routing_edit_title() : m.models_routing_add_title()}
		data={draft}
		{layout}
		{readonly}
		validate={sectionErrors}
		submitAction="save"
		onSave={save}
		animate={!rule?.id}
		onCancel={close}
		saveLabel={m.core_save()}
		busy={saving}
	>
		{#snippet slot(id)}
			{#if id === 'error' && error}
				<div class="notification-error rounded-md p-2 text-sm">{error}</div>
			{/if}
		{/snippet}
		{#snippet actions(_validation)}
			{#if rule?.id}
				<button
					type="button"
					class={twMerge('btn btn-soft text-sm', enabled ? 'btn-error' : 'btn-primary')}
					disabled={saving}
					use:tooltip={m.models_routing_enabled_hint()}
					onclick={() => (enabled = !enabled)}
				>
					{enabled ? m.models_routing_disable() : m.models_routing_enable()}
				</button>
			{/if}
		{/snippet}
	</Form>

	<Confirm
		msg={m.models_routing_delete_confirm({ name: savedName || rule?.name || '' })}
		show={deleting}
		loading={saving}
		onsuccess={remove}
		oncancel={() => (deleting = false)}
	/>
{/if}
