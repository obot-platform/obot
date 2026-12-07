<script lang="ts">
	import FieldError from './FieldError.svelte';
	import RequiredMark from './RequiredMark.svelte';
	import type { Snippet } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		id: string;
		label?: string;
		labelClass?: string;
		hint?: string;
		hintId?: string;
		required?: boolean;
		invalid?: boolean;
		message?: string;
		class?: string;
		/** Extra content inside the label, such as a character-limit hint. */
		labelDetail?: Snippet;
		children: Snippet;
	}

	let {
		id,
		label,
		labelClass,
		hint,
		hintId,
		required,
		invalid,
		message,
		class: klass,
		labelDetail,
		children
	}: Props = $props();
</script>

<div class={twMerge('flex flex-col gap-2', klass)}>
	{#if label}
		<label
			for={id}
			class={twMerge('text-sm font-light capitalize', labelClass)}
			class:error={invalid}
		>
			{label}
			{#if required}
				<RequiredMark {invalid} />
			{/if}
			{@render labelDetail?.()}
		</label>
	{/if}
	{@render children()}
	{#if hint}
		<span id={hintId} class="text-muted-content text-xs">{hint}</span>
	{/if}
	<FieldError {id} {message} />
</div>
