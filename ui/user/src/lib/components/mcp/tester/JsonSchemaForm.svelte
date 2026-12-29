<script lang="ts">
	import JsonPreview from '$lib/components/JsonPreview.svelte';
	import { m } from '$lib/i18n';
	import JsonSchemaField from './JsonSchemaField.svelte';
	import {
		defaultJSONSchemaValue,
		generatedFormRepresents,
		pruneClearedProperties,
		supportsGeneratedForm,
		validateJSONSchema,
		type JSONSchema
	} from './json-schema';
	import { untrack } from 'svelte';
	import { SvelteSet } from 'svelte/reactivity';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		schema: JSONSchema;
		disabled?: boolean;
		// Overrides the schema-derived starting value.
		initialValue?: unknown;
		onvalidchange?: (value: Record<string, unknown> | undefined) => void;
	}

	let { schema, disabled = false, initialValue, onvalidchange }: Props = $props();
	const uid = $props.id();
	const rawOnlyId = `mcp-tester-raw-only-${uid}`;
	const rawEditorId = `mcp-tester-raw-arguments-${uid}`;
	let generatedSupported = $derived(supportsGeneratedForm(schema));
	let formValue = $state<unknown>(untrack(() => initialValue ?? defaultJSONSchemaValue(schema)));
	// Raw JSON can hold a valid value the generated form cannot show; switching then
	// would display a different value than the one submitted.
	let generatedRepresents = $derived(generatedFormRepresents(schema, formValue));
	let mode = $state<'form' | 'raw'>(
		untrack(() => (generatedSupported && generatedRepresents ? 'form' : 'raw'))
	);
	let rawValue = $state(untrack(() => JSON.stringify(formValue, null, 2)));
	let rawParseError = $state<string>();
	const invalidEditors = new SvelteSet<string>();
	let submittedValue = $derived(
		mode === 'form' ? pruneClearedProperties(schema, formValue) : formValue
	);
	let validationErrors = $derived(validateJSONSchema(schema, submittedValue));
	let validObject = $derived.by(() => {
		if (
			(mode === 'form' && invalidEditors.size > 0) ||
			validationErrors.length ||
			typeof submittedValue !== 'object' ||
			submittedValue === null ||
			Array.isArray(submittedValue)
		) {
			return undefined;
		}
		return submittedValue as Record<string, unknown>;
	});

	function handleParseErrorChange(fieldID: string, invalid: boolean) {
		if (invalid) invalidEditors.add(fieldID);
		else invalidEditors.delete(fieldID);
	}

	function setMode(next: 'form' | 'raw') {
		if (next === 'raw') {
			rawValue = JSON.stringify(submittedValue, null, 2);
		} else {
			rawParseError = undefined;
		}
		mode = next;
	}

	function updateRaw(next: string) {
		rawValue = next;
		try {
			formValue = JSON.parse(next) as unknown;
			rawParseError = undefined;
		} catch (error) {
			rawParseError = error instanceof Error ? error.message : m.mcps_tester_invalid_json();
		}
	}

	$effect(() => {
		onvalidchange?.(rawParseError ? undefined : validObject);
	});
</script>

<div class="space-y-4">
	<div
		class="tabs tabs-box w-fit shadow-inner bg-base-200 dark:bg-base-100"
		role="tablist"
		aria-label={m.mcps_tester_argument_input_mode()}
	>
		{#if generatedSupported}
			<button
				type="button"
				role="tab"
				aria-selected={mode === 'form'}
				class={twMerge('tab', mode === 'form' ? 'tab-active bg-primary text-primary-content' : '')}
				disabled={!generatedRepresents}
				aria-describedby={generatedRepresents ? undefined : rawOnlyId}
				onclick={() => setMode('form')}>{m.mcps_tester_generated_form()}</button
			>
		{/if}
		<button
			type="button"
			role="tab"
			aria-selected={mode === 'raw'}
			class={twMerge('tab', mode === 'raw' ? 'tab-active bg-primary text-primary-content' : '')}
			onclick={() => setMode('raw')}>{m.mcps_tester_raw_json()}</button
		>
		{#if generatedSupported && !generatedRepresents}
			<p id={rawOnlyId} class="text-xs text-muted-content">
				{m.mcps_tester_raw_json_only_value()}
			</p>
		{/if}
	</div>

	{#if mode === 'form'}
		<JsonSchemaField
			{schema}
			value={formValue}
			label={m.mcps_runtime_arguments()}
			path="arguments"
			required
			{disabled}
			onchange={(value) => (formValue = value)}
			onparseerrorchange={handleParseErrorChange}
		/>
	{:else}
		<label for={rawEditorId} class="block text-sm font-medium"
			>{m.mcps_tester_arguments_json()}</label
		>
		<textarea
			id={rawEditorId}
			class="text-input-filled min-h-40 w-full font-mono text-sm"
			value={rawValue}
			{disabled}
			aria-invalid={Boolean(rawParseError)}
			oninput={(event) => updateRaw(event.currentTarget.value)}></textarea>
	{/if}

	{#if rawParseError}
		<p class="text-sm text-error" role="alert">
			{m.mcps_tester_invalid_json_error({ error: rawParseError })}
		</p>
	{:else if validationErrors.length}
		<div class="alert alert-error alert-soft">
			<ul
				class="list-disc space-y-1 pl-4 text-sm text-error"
				aria-label={m.mcps_tester_argument_validation_errors()}
			>
				{#each validationErrors as error (error)}
					<li>{error}</li>
				{/each}
			</ul>
		</div>
	{/if}

	<details>
		<summary class="cursor-pointer text-sm font-medium">{m.mcps_tester_input_schema()}</summary>
		<JsonPreview value={schema} class="mt-2" ariaLabel={m.mcps_tester_tool_input_schema()} />
	</details>
</div>
