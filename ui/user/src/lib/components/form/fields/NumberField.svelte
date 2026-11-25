<script lang="ts">
	import FieldFrame from '../FieldFrame.svelte';
	import type { FieldView, FieldProps } from '../defineForm';
	import { twMerge } from 'tailwind-merge';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { field, ...control }: Props = $props();
</script>

<FieldFrame
	id={control.id}
	label={control.label}
	labelClass={field.labelClass}
	hint={control.hint}
	hintId={control.hint ? (field.hintId ?? `${control.id}-hint`) : undefined}
	required={control.required && !control.readonly}
	invalid={control.invalid}
	message={control.message}
	class={field.class}
>
	<input
		{...control.attrs}
		name={control.name}
		type="number"
		class={twMerge('text-input-filled', field.inputClass)}
		class:error={control.invalid}
		aria-required={control.required ? 'true' : undefined}
		required={control.required || undefined}
		disabled={control.disabled || control.readonly}
		placeholder={field.placeholder?.()}
		min={field.min}
		max={field.max}
		step={field.step}
		value={typeof control.value === 'number' ? control.value : ''}
		oninput={(event) => {
			const raw = event.currentTarget.value;
			control.onChange(raw === '' ? null : Number(raw));
			field.onInput?.();
		}}
	/>
</FieldFrame>
