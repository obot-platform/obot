<script lang="ts">
	import MarkdownInput from '$lib/components/MarkdownInput.svelte';
	import type { FieldView, FieldProps } from '../defineForm';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { field, ...control }: Props = $props();

	let text = $derived(typeof control.value === 'string' ? control.value : '');
	let hintId = $derived(control.hint ? (field.hintId ?? `${control.id}-hint`) : undefined);
</script>

<div id="{control.id}-container" class={field.class ?? 'flex flex-col gap-1'}>
	<span id={control.id} class="text-sm font-light capitalize">
		{control.label}
		{#if control.hint}
			<span id={hintId} class="text-muted-content text-xs">{control.hint}</span>
		{/if}
	</span>
	<MarkdownInput
		disabled={control.disabled || control.readonly}
		placeholder={field.placeholder?.()}
		labelledBy={control.id}
		describedBy={hintId}
		bind:value={() => text, (next) => control.onChange(next)}
	/>
</div>
