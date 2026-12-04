<script lang="ts">
	import Confirm from '$lib/components/Confirm.svelte';
	import Select from '$lib/components/Select.svelte';
	import Skeleton from '$lib/components/Skeleton.svelte';
	import Form from '$lib/components/form/Form.svelte';
	import {
		defineForm,
		fieldComponent,
		group,
		header,
		sectionField,
		slot,
		stringField
	} from '$lib/components/form/defineForm';
	import { parseErrorContent } from '$lib/errors';
	import type { FormValidation } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import {
		guardrailFieldLabel,
		guardrailFindingMessage,
		guardrailTypeDescription,
		guardrailTypeLabel
	} from '$lib/services/llm-gateway/guardrail-text';
	import {
		createGuardrail,
		deleteGuardrail,
		getGuardrail,
		listGuardrailProviders,
		loadGuardrailFieldOptions,
		testGuardrail,
		updateGuardrail,
		type GuardrailField,
		type GuardrailProvider,
		type GuardrailStage,
		type GuardrailTarget,
		type Guardrail,
		type GuardrailTestResult
	} from '$lib/services/llm-gateway/guardrails';
	import { profile, notifications } from '$lib/stores';
	import GuardrailSettings from './GuardrailSettings.svelte';
	import { setGuardrailFormContext } from './guardrailFormContext';
	import { onMount } from 'svelte';

	type GuardrailDraft = { name: string; description: string };

	interface Props {
		/** The saved guardrail to edit; omit it to create one of `type`. */
		id?: string;
		/** The provider type of a new guardrail. */
		type?: string;
		/**
		 * Shows the form in a dialog: without the test section, which needs a saved guardrail,
		 * and with its buttons inline rather than pinned to the bottom of the page.
		 */
		embedded?: boolean;
		/** Receives the form's title, for the page or dialog around it. */
		onTitle?: (title: string) => void;
		onSaved?: (guardrail: Guardrail, created: boolean) => void;
		onCancel: () => void;
	}

	let { id, type, embedded = false, onTitle, onSaved, onCancel }: Props = $props();

	// A new guardrail's ID once it is saved; the form stays open so it can be tested.
	let createdID = $state<string>();
	let guardrailID = $derived(createdID ?? id);
	let isNew = $derived(!guardrailID);

	let loading = $state(true);
	let saving = $state(false);
	let deleting = $state(false);
	let error = $state('');
	let loadError = $state('');

	let provider = $state<GuardrailProvider>();
	let draft = $state<GuardrailDraft>({ name: '', description: '' });
	let savedName = $state('');
	let values = $state<Record<string, unknown>>({});
	// List fields are edited as one entry per line.
	let listText = $state<Record<string, string>>({});
	let secrets = $state<Record<string, string>>({});
	let configuredSecrets = $state<string[]>([]);
	// Choices loaded from the configured service, by field.
	let serviceOptions = $state<Record<string, string[]>>({});
	let loadingOptions = $state<string>();
	let optionsError = $state<Record<string, string>>({});
	let guardrailError = $state('');

	let testTarget = $state<GuardrailTarget>('llm');
	let testStage = $state<GuardrailStage>('input');
	let testText = $state('');
	let testing = $state(false);
	let testResult = $state<GuardrailTestResult>();
	let testError = $state('');

	let readonly = $derived(profile.current.isAdminReadonly?.());
	// Testing needs a saved guardrail, and auditors can't run tests.
	let testDisabled = $derived(isNew || !!readonly);

	// List fields without known choices are edited as text, one entry per line.
	function isTextList(f: GuardrailField) {
		return f.type === 'list' && !f.options?.length && !f.optionsFromService;
	}

	async function loadOptions(f: GuardrailField) {
		if (!provider) return;
		loadingOptions = f.name;
		optionsError[f.name] = '';
		try {
			serviceOptions[f.name] = await loadGuardrailFieldOptions(
				provider.type,
				f.name,
				{ guardrailID, config: buildConfig() },
				{ dontLogErrors: true }
			);
		} catch (e) {
			optionsError[f.name] = parseErrorContent(e).message;
		} finally {
			loadingOptions = undefined;
		}
	}

	function applyConfig(fields: GuardrailField[], config: Record<string, unknown>) {
		const next: Record<string, unknown> = {};
		const nextLists: Record<string, string> = {};
		for (const f of fields) {
			if (f.sensitive) continue;
			const v = config[f.name] ?? f.default;
			if (isTextList(f)) {
				nextLists[f.name] = Array.isArray(v) ? v.join('\n') : typeof v === 'string' ? v : '';
			} else if (f.type === 'list') {
				next[f.name] = Array.isArray(v) ? v : [];
			} else if (f.type === 'bool') {
				next[f.name] = v === true || v === 'true';
			} else if (f.type === 'number') {
				const n = typeof v === 'string' && v.trim() !== '' ? Number(v) : v;
				next[f.name] = typeof n === 'number' && Number.isFinite(n) ? n : null;
			} else {
				next[f.name] = v ?? '';
			}
		}
		values = next;
		listText = nextLists;
	}

	onMount(async () => {
		try {
			const providers = await listGuardrailProviders();
			if (isNew) {
				provider = providers.find((p) => p.type === type);
				if (!provider) {
					loadError = type ? m.guardrails_unknown_type({ type }) : m.guardrails_no_type_selected();
					return;
				}
				draft.name = guardrailTypeLabel(provider);
				applyConfig(provider.fields, {});
				return;
			}
			const p = await getGuardrail(guardrailID!);
			provider = providers.find((x) => x.type === p.type);
			draft.name = p.name;
			savedName = p.name;
			draft.description = p.description ?? '';
			configuredSecrets = p.configuredSecrets ?? [];
			guardrailError = p.error ?? '';
			if (!provider) {
				loadError = m.guardrails_unknown_type({ type: p.type });
				return;
			}
			applyConfig(provider.fields, p.config ?? {});
		} finally {
			loading = false;
		}
	});

	function isMissing(f: NonNullable<typeof provider>['fields'][number]) {
		if (!f.required || f.type === 'bool') return false;
		if (f.sensitive) return !secrets[f.name]?.trim() && !configuredSecrets.includes(f.name);
		if (f.type === 'list') {
			return isTextList(f) ? !listText[f.name]?.trim() : !(values[f.name] as string[])?.length;
		}
		const v = values[f.name];
		return v === undefined || v === null || v === '';
	}

	function sectionErrors(): Record<string, string | true> {
		const errors: Record<string, string | true> = {};
		const current = provider;
		if (!current) return errors;
		for (const field of current.fields) {
			if (isMissing(field)) {
				errors[`field.${field.name}`] = m.core_value_required({
					field: guardrailFieldLabel(current.type, field)
				});
			}
		}
		return errors;
	}

	function buildConfig() {
		const config: Record<string, unknown> = {};
		for (const f of provider?.fields ?? []) {
			if (f.sensitive) {
				const v = secrets[f.name]?.trim();
				if (v) config[f.name] = v;
				continue;
			}
			if (isTextList(f)) {
				const items = (listText[f.name] ?? '')
					.split('\n')
					.map((s) => s.trim())
					.filter(Boolean);
				if (items.length) config[f.name] = items;
				continue;
			}
			const v = values[f.name];
			if (v === undefined || v === null || v === '') continue;
			config[f.name] = f.type === 'number' ? Number(v) : v;
		}
		return config;
	}

	async function save(_validation: FormValidation<string>) {
		if (!provider || readonly) return;
		saving = true;
		error = '';
		try {
			const body = {
				name: draft.name.trim(),
				description: draft.description,
				type: provider.type,
				config: buildConfig()
			};
			const saved = guardrailID
				? await updateGuardrail(guardrailID, body, { dontLogErrors: true })
				: await createGuardrail(body, { dontLogErrors: true });
			savedName = saved.name;
			configuredSecrets = saved.configuredSecrets ?? [];
			guardrailError = saved.error ?? '';
			secrets = {};
			const created = !guardrailID;
			notifications.add(created ? m.guardrails_created() : m.guardrails_saved(), 'success');
			if (created && saved.id) {
				createdID = saved.id;
			}
			onSaved?.(saved, created);
		} catch (e) {
			error = parseErrorContent(e).message;
		} finally {
			saving = false;
		}
	}

	async function runTest() {
		if (!guardrailID) return;
		testing = true;
		testError = '';
		testResult = undefined;
		try {
			testResult = await testGuardrail(
				guardrailID,
				{ target: testTarget, stage: testStage, text: testText },
				{ dontLogErrors: true }
			);
		} catch (e) {
			testError = parseErrorContent(e).message;
		} finally {
			testing = false;
		}
	}

	async function remove() {
		if (!guardrailID) return;
		saving = true;
		error = '';
		try {
			await deleteGuardrail(guardrailID, { dontLogErrors: true });
			deleting = false;
			onCancel();
		} catch (e) {
			error = parseErrorContent(e).message;
			deleting = false;
		} finally {
			saving = false;
		}
	}

	let title = $derived(
		isNew
			? provider
				? m.guardrails_new_title({ type: guardrailTypeLabel(provider) })
				: m.guardrails_new_title_generic()
			: draft.name || m.guardrails_fallback_title()
	);
	$effect(() => onTitle?.(title));
	const testTargets = [
		{ id: 'llm', label: 'LLM' },
		{ id: 'mcp', label: 'MCP' }
	];
	const testStages = [
		{ id: 'input', label: m.core_col_input() },
		{ id: 'output', label: m.core_col_output() }
	];

	setGuardrailFormContext({
		get provider() {
			return provider!;
		},
		get values() {
			return values;
		},
		get listText() {
			return listText;
		},
		get secrets() {
			return secrets;
		},
		get configuredSecrets() {
			return configuredSecrets;
		},
		get serviceOptions() {
			return serviceOptions;
		},
		get loadingOptions() {
			return loadingOptions;
		},
		get optionsError() {
			return optionsError;
		},
		get readonly() {
			return readonly;
		},
		loadOptions
	});

	const layout = defineForm<GuardrailDraft>([
		header({
			title: () => savedName,
			when: () => !!(guardrailID && !embedded),
			onDelete: () => (deleting = true),
			deleteLabel: () => m.guardrails_delete_tooltip(),
			deleteDisabled: () => saving
		}),
		group({
			children: [
				slot({ id: 'intro' }),
				group({
					columns: 2,
					children: [
						stringField('name', {
							label: () => m.core_name(),
							required: true,
							domId: 'guardrail-name',
							class: 'gap-1'
						}),
						stringField('description', {
							label: () => m.core_description(),
							domId: 'guardrail-description',
							class: 'gap-1'
						})
					]
				}),
				slot({ id: 'guardrailError', when: () => !!guardrailError })
			]
		}),
		sectionField('settings', fieldComponent(GuardrailSettings)),
		slot({ id: 'test', when: () => !embedded }),
		slot({ id: 'error', when: () => !!error })
	]);
</script>

{#if loading && !loadError}
	<Skeleton type="card" count={2} />
{:else if loadError || !provider}
	<div class="notification-error rounded-md p-3 text-sm">{loadError}</div>
{:else}
	<Form
		data={draft}
		{layout}
		{readonly}
		validate={sectionErrors}
		submitAction="save"
		checkOnSubmit={() => !readonly}
		onSave={save}
		animate={!guardrailID && !embedded}
		{onCancel}
		saveLabel={m.core_save()}
		busy={saving}
		classes={{
			footer: embedded ? 'bg-base-100 dark:bg-base-300' : ''
		}}
	>
		{#snippet slot(id)}
			{#if id === 'intro' && provider}
				<div>
					<h2 class="text-lg font-semibold">{guardrailTypeLabel(provider)}</h2>
					<p class="text-muted-content text-sm">{guardrailTypeDescription(provider)}</p>
				</div>
			{:else if id === 'guardrailError' && guardrailError}
				<div class="notification-alert rounded-md p-3 text-sm">{guardrailError}</div>
			{:else if id === 'test'}
				<section class="paper gap-6 p-4">
					<div>
						<h2 class="text-lg font-semibold">{m.guardrails_test_heading()}</h2>
						<p class="text-muted-content text-sm">
							{isNew ? m.guardrails_test_save_first() : m.guardrails_test_description()}
						</p>
					</div>
					<div class="flex flex-wrap gap-3">
						<div class="flex w-40 flex-col gap-1">
							<span id="test-target-label" class="text-sm font-light"
								>{m.guardrails_test_target()}</span
							>
							<Select
								id="test-target"
								ariaLabelledby="test-target-label"
								class="bg-base-200 dark:bg-base-200 dark:border-base-400 border border-transparent shadow-inner"
								options={testTargets}
								selected={testTarget}
								onSelect={(option) => (testTarget = option.id as GuardrailTarget)}
								disabled={testDisabled}
							/>
						</div>
						<div class="flex w-40 flex-col gap-1">
							<span id="test-stage-label" class="text-sm font-light"
								>{m.guardrails_test_stage()}</span
							>
							<Select
								id="test-stage"
								ariaLabelledby="test-stage-label"
								class="bg-base-200 dark:bg-base-200 dark:border-base-400 border border-transparent shadow-inner"
								options={testStages}
								selected={testStage}
								onSelect={(option) => (testStage = option.id as GuardrailStage)}
								disabled={testDisabled}
							/>
						</div>
					</div>
					<div class="flex flex-col gap-1">
						<label for="test-text" class="text-sm font-light"
							>{m.guardrails_test_sample_text()}</label
						>
						<textarea
							id="test-text"
							class="text-input-filled min-h-24 text-sm"
							bind:value={testText}
							disabled={testDisabled}></textarea>
					</div>
					<button
						type="button"
						class="btn btn-secondary w-fit text-sm"
						disabled={testDisabled || testing || !testText.trim()}
						onclick={runTest}
					>
						{#if testing}<Loading class="size-4" />{:else}{m.guardrails_run_test()}{/if}
					</button>
					{#if testError || testResult?.error}
						<div class="notification-error rounded-md p-3 text-sm">
							{testError || testResult?.error}
						</div>
					{:else if testResult}
						{#if testResult.findings.length === 0}
							<span class="text-success text-sm">{m.guardrails_no_findings()}</span>
						{:else}
							<div class="flex flex-col gap-1">
								<span class="text-sm font-medium">
									{testResult.findings.length === 1
										? m.guardrails_findings_one({ count: testResult.findings.length })
										: m.guardrails_findings_other({ count: testResult.findings.length })}
								</span>
								<ul class="flex flex-col gap-1 text-sm">
									{#each testResult.findings as f, i (i)}
										<li>
											<span class="bg-error/15 text-error rounded-full px-2 py-0.5 text-xs"
												>{f.category}</span
											>
											{#if f.count && f.count > 1}<span class="text-xs">×{f.count}</span>{/if}
											{#if f.message}<span class="text-muted-content text-xs"
													>{guardrailFindingMessage(f.message)}</span
												>{/if}
										</li>
									{/each}
								</ul>
							</div>
							{#if testResult.redactedText}
								<div class="flex flex-col gap-1">
									<span class="text-sm font-medium">{m.guardrails_redacted_text()}</span>
									<pre
										class="bg-base-200 dark:bg-base-100 rounded-md p-3 text-xs whitespace-pre-wrap">{testResult.redactedText}</pre>
								</div>
							{:else if !testResult.canRedact}
								<span class="text-muted-content text-xs">
									{m.guardrails_cannot_redact()}
								</span>
							{/if}
						{/if}
					{/if}
				</section>
			{:else if id === 'error' && error}
				<div class="notification-error rounded-md p-3 text-sm">{error}</div>
			{/if}
		{/snippet}
	</Form>

	<Confirm
		msg={m.core_delete_named_component({
			name: savedName || m.guardrails_fallback_title()
		})}
		show={deleting}
		loading={saving}
		onsuccess={remove}
		oncancel={() => (deleting = false)}
	/>
{/if}
