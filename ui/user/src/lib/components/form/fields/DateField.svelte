<script lang="ts">
	import DatePicker from '$lib/components/DatePicker.svelte';
	import FieldFrame from '../FieldFrame.svelte';
	import type { FieldView, FieldProps } from '../defineForm';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { field, ...control }: Props = $props();
</script>

<FieldFrame
	id={control.id}
	label={control.label}
	labelClass={field.labelClass}
	hint={control.hint}
	hintId={control.hint ? `${control.id}-hint` : undefined}
	required={control.required && !control.readonly}
	invalid={control.invalid}
	message={control.message}
	class={field.class}
>
	<DatePicker
		id={control.id}
		value={control.value instanceof Date ? control.value : null}
		minDate={field.minDate}
		maxDate={field.maxDate}
		placeholder={field.placeholder?.()}
		disabled={control.disabled || control.readonly}
		invalid={control.invalid}
		ariaDescribedby={control.attrs['aria-describedby']}
		onChange={(date) => {
			control.onChange(date);
			field.onInput?.();
		}}
	/>
</FieldFrame>
