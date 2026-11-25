<script lang="ts">
	import Select from '$lib/components/Select.svelte';
	import SensitiveInput from '$lib/components/SensitiveInput.svelte';
	import FieldError from '$lib/components/form/FieldError.svelte';
	import RequiredMark from '$lib/components/form/RequiredMark.svelte';
	import type { FieldProps, FieldView } from '$lib/components/form/defineForm';
	import BooleanField from '$lib/components/form/fields/BooleanField.svelte';
	import NumberField from '$lib/components/form/fields/NumberField.svelte';
	import StringField from '$lib/components/form/fields/StringField.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import {
		guardrailFieldDescription,
		guardrailFieldLabel
	} from '$lib/services/llm-gateway/guardrail-text';
	import type { GuardrailField } from '$lib/services/llm-gateway/guardrails';
	import { getGuardrailFormContext } from './guardrailFormContext';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { validation }: Props = $props();

	const ctx = getGuardrailFormContext();
	const DEFAULT_OPTION = '__default';

	function isTextList(field: GuardrailField) {
		return field.type === 'list' && !field.options?.length && !field.optionsFromService;
	}

	function listChoices(field: GuardrailField) {
		const defaults = Array.isArray(field.default) ? (field.default as string[]) : [];
		return [
			...new Set([
				...(field.options ?? []),
				...defaults,
				...((ctx.values[field.name] as string[]) ?? []),
				...(ctx.serviceOptions[field.name] ?? [])
			])
		];
	}

	function toggleOption(name: string, option: string, checked: boolean) {
		const current = (ctx.values[name] as string[]) ?? [];
		ctx.values[name] = checked ? [...current, option] : current.filter((item) => item !== option);
	}
</script>

<section class="paper gap-6 p-4">
	<div>
		<h2 class="text-lg font-semibold">{m.guardrails_settings_heading()}</h2>
		<p class="text-muted-content text-sm">{m.guardrails_settings_description()}</p>
	</div>
	{#each ctx.provider.fields as field (field.name)}
		{@const inputID = `field-${field.name}`}
		{@const fieldLabel = guardrailFieldLabel(ctx.provider.type, field)}
		{@const fieldDescription = guardrailFieldDescription(ctx.provider.type, field)}
		{@const fieldKey = `field.${field.name}`}
		{@const invalid = validation.has(fieldKey)}
		{@const shared = {
			id: inputID,
			name: field.name,
			label: fieldLabel,
			hint: fieldDescription,
			required: !!field.required && field.type !== 'bool',
			readonly: !!ctx.readonly,
			disabled: !!ctx.readonly,
			root: ctx.values,
			invalid,
			message: validation.message(fieldKey),
			attrs: validation.attrs(fieldKey, inputID),
			validation
		}}
		{#if field.type === 'bool'}
			<BooleanField
				{...shared}
				value={ctx.values[field.name] === true}
				onChange={(value) => {
					ctx.values[field.name] = value === true;
				}}
				field={{ kind: 'boolean', key: field.name }}
			/>
		{:else if !field.sensitive && (field.type === 'text' || field.type === 'textarea')}
			<StringField
				{...shared}
				value={String(ctx.values[field.name] ?? '')}
				onChange={(value) => {
					ctx.values[field.name] = typeof value === 'string' ? value : '';
				}}
				field={{
					kind: 'string',
					key: field.name,
					multiline: field.type === 'textarea',
					inputClass: field.type === 'textarea' ? 'min-h-24 text-sm' : undefined,
					placeholder:
						field.type === 'text' && typeof field.default === 'string'
							? () => String(field.default)
							: undefined
				}}
			/>
		{:else if !field.sensitive && field.type === 'number'}
			<NumberField
				{...shared}
				value={typeof ctx.values[field.name] === 'number' ? ctx.values[field.name] : null}
				onChange={(value) => {
					ctx.values[field.name] = value;
				}}
				field={{ kind: 'number', key: field.name, step: 'any', inputClass: 'w-40' }}
			/>
		{:else}
			<div class="flex flex-col gap-1">
				<label
					for={inputID}
					id={`${inputID}-label`}
					class="text-sm font-light"
					class:error={invalid}
				>
					{fieldLabel}
					{#if field.required}<RequiredMark {invalid} />{/if}
				</label>
				{#if field.sensitive}
					<SensitiveInput
						name={inputID}
						textarea={field.type === 'textarea'}
						bind:value={() => ctx.secrets[field.name] ?? '', (v) => (ctx.secrets[field.name] = v)}
						placeholder={ctx.configuredSecrets.includes(field.name)
							? m.guardrails_secret_configured_placeholder()
							: undefined}
						disabled={ctx.readonly}
						error={invalid}
					/>
				{:else if field.type === 'select'}
					<Select
						id={inputID}
						ariaLabelledby={`${inputID}-label`}
						classes={{ root: 'w-full md:w-72' }}
						class="bg-base-200 dark:bg-base-200 dark:border-base-400 border border-transparent shadow-inner"
						options={[
							...(field.required ? [] : [{ id: DEFAULT_OPTION, label: m.core_default() }]),
							...(field.options ?? []).map((o) => ({ id: o, label: o }))
						]}
						selected={(ctx.values[field.name] as string) || DEFAULT_OPTION}
						onSelect={(option) =>
							(ctx.values[field.name] = option.id === DEFAULT_OPTION ? '' : option.id)}
						disabled={ctx.readonly}
						{invalid}
					/>
				{:else if field.type === 'list' && !isTextList(field)}
					<div
						id={inputID}
						class="flex flex-wrap gap-x-4 gap-y-1 rounded-md"
						class:ring-1={invalid}
						class:ring-error={invalid}
						data-invalid={invalid ? '' : undefined}
					>
						{#each listChoices(field) as option (option)}
							<label class="flex items-center gap-2 text-sm">
								<input
									type="checkbox"
									class="checkbox checkbox-sm"
									checked={((ctx.values[field.name] as string[]) ?? []).includes(option)}
									disabled={ctx.readonly}
									onchange={(e) =>
										toggleOption(field.name, option, (e.target as HTMLInputElement).checked)}
								/>
								<span class="font-mono text-xs">{option}</span>
							</label>
						{/each}
					</div>
					{#if field.optionsFromService && !ctx.readonly}
						<button
							type="button"
							class="btn btn-secondary btn-sm mt-1 w-fit text-xs"
							disabled={ctx.loadingOptions === field.name}
							onclick={() => ctx.loadOptions(field)}
						>
							{#if ctx.loadingOptions === field.name}<Loading
									class="size-4"
								/>{:else}{m.guardrails_load_service_options()}{/if}
						</button>
					{/if}
					{#if ctx.optionsError[field.name]}
						<div class="notification-error rounded-md p-2 text-xs">
							{ctx.optionsError[field.name]}
						</div>
					{/if}
				{:else if field.type === 'list'}
					<textarea
						id={inputID}
						class="text-input-filled min-h-20 font-mono text-sm"
						class:error={invalid}
						aria-invalid={invalid ? 'true' : undefined}
						placeholder={m.guardrails_one_per_line()}
						bind:value={ctx.listText[field.name]}
						disabled={ctx.readonly}></textarea>
				{:else}
					<input
						id={inputID}
						class="text-input-filled"
						class:error={invalid}
						aria-invalid={invalid ? 'true' : undefined}
						bind:value={
							() => String(ctx.values[field.name] ?? ''), (v) => (ctx.values[field.name] = v)
						}
						placeholder={typeof field.default === 'string' ? field.default : undefined}
						disabled={ctx.readonly}
					/>
				{/if}
				<FieldError id={inputID} message={validation.message(fieldKey)} />
				{#if fieldDescription}
					<span class="text-muted-content text-xs">{fieldDescription}</span>
				{/if}
			</div>
		{/if}
	{:else}
		<span class="text-muted-content text-sm">{m.guardrails_no_settings()}</span>
	{/each}
</section>
