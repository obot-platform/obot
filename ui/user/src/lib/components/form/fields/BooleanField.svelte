<script lang="ts">
	import Toggle from '$lib/components/Toggle.svelte';
	import FieldError from '../FieldError.svelte';
	import type { FieldView, FieldProps } from '../defineForm';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { field, ...control }: Props = $props();
	let checked = $derived(control.value === true);
</script>

{#if field.control === 'radio'}
	<fieldset
		class={field.class ?? 'flex flex-col gap-2'}
		data-invalid={control.invalid ? '' : undefined}
	>
		{#if control.label}
			<legend class="text-sm font-light" class:text-error={control.invalid}>{control.label}</legend>
		{/if}
		<label class="flex items-center gap-2 text-sm">
			<input
				type="radio"
				name={control.name}
				class="radio radio-sm"
				{checked}
				disabled={control.disabled || control.readonly}
				onchange={() => control.onChange(true)}
			/>
			{field.trueLabel?.()}
		</label>
		<label class="flex items-center gap-2 text-sm">
			<input
				type="radio"
				name={control.name}
				class="radio radio-sm"
				checked={!checked}
				disabled={control.disabled || control.readonly}
				onchange={() => control.onChange(false)}
			/>
			{field.falseLabel?.()}
		</label>
		{#if control.hint}<span class="text-muted-content text-xs">{control.hint}</span>{/if}
		<FieldError id={control.id} message={control.message} />
	</fieldset>
{:else}
	<div class={field.class ?? 'flex flex-col gap-1'}>
		<Toggle
			id={control.id}
			label={control.label ?? ''}
			labelInline
			{checked}
			disabled={control.disabled || control.readonly}
			classes={field.labelClass ? { label: field.labelClass } : undefined}
			onChange={(next) => {
				control.onChange(next);
				field.onInput?.();
			}}
		/>
		{#if control.hint}<p class="text-muted-content text-xs">{control.hint}</p>{/if}
		<FieldError id={control.id} message={control.message} />
	</div>
{/if}
