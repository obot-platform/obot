<script lang="ts">
	import Select from '$lib/components/Select.svelte';
	import FieldError from '../FieldError.svelte';
	import RequiredMark from '../RequiredMark.svelte';
	import type { FieldView, FieldProps } from '../defineForm';
	import { twMerge } from 'tailwind-merge';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { field, ...control }: Props = $props();
	let options = $derived(
		typeof field.options === 'function' ? field.options() : (field.options ?? [])
	);
	let selected = $derived(typeof control.value === 'string' ? control.value : '');
</script>

{#if field.control === 'radio'}
	<fieldset
		class={field.class ?? 'flex flex-col gap-2'}
		data-invalid={control.invalid ? '' : undefined}
	>
		{#if control.label}
			<legend class="text-sm font-light" class:error={control.invalid}>
				{control.label}
				{#if control.required && !control.readonly}<RequiredMark invalid={control.invalid} />{/if}
			</legend>
		{/if}
		{#each options as option (option.id)}
			<label class="flex items-center gap-2 text-sm">
				<input
					type="radio"
					name={control.name}
					class="radio radio-sm"
					value={option.id}
					checked={selected === option.id}
					disabled={control.disabled || control.readonly || option.disabled}
					required={control.required || undefined}
					onchange={() => control.onChange(option.id)}
				/>
				{option.label}
			</label>
		{/each}
		{#if control.hint}<span class="text-muted-content text-xs">{control.hint}</span>{/if}
		<FieldError id={control.id} message={control.message} />
	</fieldset>
{:else}
	<div class={twMerge('flex flex-col gap-2', field.class)}>
		{#if control.label}
			<span id="{control.id}-label" class="text-sm font-light" class:error={control.invalid}>
				{control.label}
				{#if control.required && !control.readonly}<RequiredMark invalid={control.invalid} />{/if}
			</span>
		{/if}
		<Select
			id={control.id}
			ariaLabelledby={control.label ? `${control.id}-label` : undefined}
			ariaDescribedby={control.attrs['aria-describedby']}
			{options}
			{selected}
			invalid={control.invalid}
			disabled={control.disabled || control.readonly}
			placeholder={field.placeholder?.()}
			onSelect={(option) => {
				control.onChange(String(option.id));
				field.onInput?.();
			}}
		/>
		{#if control.hint}<span class="text-muted-content text-xs">{control.hint}</span>{/if}
		<FieldError id={control.id} message={control.message} />
	</div>
{/if}
