<script lang="ts">
	import SensitiveInput from '$lib/components/SensitiveInput.svelte';
	import FieldFrame from '../FieldFrame.svelte';
	import type { FieldView, FieldProps } from '../defineForm';
	import type { FullAutoFill } from 'svelte/elements';
	import { twMerge } from 'tailwind-merge';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { field, ...control }: Props = $props();

	let text = $derived(typeof control.value === 'string' ? control.value : '');
	let hintId = $derived(control.hint ? (field.hintId ?? `${control.id}-hint`) : undefined);
	let count = $derived(field.maxLimit ? Array.from(text).length : 0);
	let overLimit = $derived(!!field.maxLimit && count > field.maxLimit.limit);
	let describedBy = $derived(
		[control.attrs['aria-describedby'], field.maxLimit ? `${control.id}-count` : undefined]
			.filter(Boolean)
			.join(' ') || undefined
	);
</script>

<FieldFrame
	id={control.id}
	label={control.label}
	labelClass={field.labelClass}
	hint={field.maxLimit ? undefined : control.hint}
	{hintId}
	required={control.required && !control.readonly}
	invalid={control.invalid}
	message={field.maxLimit ? undefined : control.message}
	class={field.class}
>
	{#snippet labelDetail()}
		{#if field.maxLimit}
			<span id={hintId} class="text-muted-content text-xs">{field.maxLimit.hint()}</span>
		{/if}
	{/snippet}
	{#if field.sensitive}
		<SensitiveInput
			name={control.id}
			autocomplete={(field.autocomplete as FullAutoFill) ?? 'new-password'}
			minlength={field.minlength}
			required={control.required}
			disabled={control.disabled || control.readonly}
			error={control.invalid}
			describedby={control.attrs['aria-describedby']}
			placeholder={field.placeholder?.()}
			data1pIgnore={field.data1pIgnore ?? true}
			class={field.inputClass}
			textarea={field.multiline}
			oninput={() => field.onInput?.()}
			bind:value={() => text, (next) => control.onChange(next)}
		/>
	{:else if field.multiline}
		<textarea
			{...control.attrs}
			name={control.name}
			class={twMerge(
				'text-input-filled min-h-28 resize-y',
				field.monospace && 'font-mono text-sm',
				field.inputClass
			)}
			class:error={control.invalid}
			aria-required={control.required ? 'true' : undefined}
			required={control.required || undefined}
			disabled={control.disabled || control.readonly}
			placeholder={field.placeholder?.()}
			autocomplete={field.autocomplete as FullAutoFill | undefined}
			autocapitalize={field.autocapitalize}
			spellcheck={field.spellcheck}
			maxlength={field.maxlength}
			value={text}
			oninput={(event) => {
				control.onChange(event.currentTarget.value);
				field.onInput?.();
			}}></textarea>
	{:else}
		<input
			{...control.attrs}
			name={control.name}
			type={field.inputType ?? 'text'}
			inputmode={field.inputMode}
			class={twMerge('text-input-filled', field.monospace && 'font-mono text-sm', field.inputClass)}
			class:error={control.invalid}
			aria-required={control.required ? 'true' : undefined}
			aria-describedby={describedBy}
			required={control.required || undefined}
			disabled={control.disabled || control.readonly}
			placeholder={field.placeholder?.()}
			autocomplete={field.autocomplete as FullAutoFill | undefined}
			autocapitalize={field.autocapitalize}
			autocorrect={field.autocorrect}
			spellcheck={field.spellcheck}
			minlength={field.minlength}
			maxlength={field.maxLimit?.limit ?? field.maxlength}
			value={text}
			oninput={(event) => {
				control.onChange(event.currentTarget.value);
				field.onInput?.();
			}}
		/>
	{/if}
	{#if field.maxLimit}
		<div class="flex justify-between gap-4 -mb-4">
			{#if control.message}
				<p id="{control.id}-error" class="text-xs text-error">{control.message}</p>
			{:else}
				<p></p>
			{/if}
			<span
				id="{control.id}-count"
				class={twMerge(
					'text-muted-content flex justify-end pl-0.5 text-xs',
					control.invalid && overLimit && 'text-error'
				)}
				aria-live="polite"
			>
				{count} / {field.maxLimit.limit}
			</span>
		</div>
	{/if}
</FieldFrame>
