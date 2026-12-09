<script lang="ts">
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import { m } from '$lib/i18n';
	import type { Placement } from '@floating-ui/dom';
	import { Check, Copy } from '@lucide/svelte';
	import { untrack } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		id?: string;
		text?: string;
		class?: string;
		tooltipText?: string;
		// Where the tooltip opens, above the button by default. Use `bottom` under a header, which covers a tooltip above.
		tooltipPlacement?: Placement;
		buttonText?: string;
		disabled?: boolean;
		classes?: {
			button?: string;
		};
		showTextLeft?: boolean;
		noButtonText?: boolean;
	}

	let {
		id,
		text,
		class: clazz = '',
		tooltipText = m.core_copy(),
		tooltipPlacement,
		buttonText,
		disabled,
		classes,
		showTextLeft,
		noButtonText
	}: Props = $props();
	let message = $state<string>(untrack(() => tooltipText));
	let buttonTextToShow = $state(untrack(() => buttonText));
	let copied = $state(false);
	// Icon-only variants have no accessible name of their own; the tooltip is
	// rendered in a portal marked aria-hidden, so it cannot supply one either.
	let visibleText = $derived(noButtonText ? undefined : buttonTextToShow);
	const COPIED_TEXT = m.core_copied();

	function fallbackCopy(textToCopy: string): boolean {
		const previousActiveElement = document.activeElement;
		const textArea = document.createElement('textarea');
		textArea.value = textToCopy;

		textArea.style.position = 'fixed';
		textArea.style.left = '-9999px';
		textArea.style.top = '0';
		document.body.appendChild(textArea);

		textArea.focus();
		textArea.select();

		try {
			// is deprecated but still works for those without navigator.clipboard context
			return document.execCommand('copy');
		} catch {
			return false;
		} finally {
			document.body.removeChild(textArea);
			(previousActiveElement as HTMLElement)?.focus?.();
		}
	}

	export async function copy() {
		if (!text) return;

		let success: boolean;

		if (navigator.clipboard) {
			try {
				await navigator.clipboard.writeText(text);
				success = true;
			} catch {
				success = fallbackCopy(text);
			}
		} else {
			success = fallbackCopy(text);
		}

		if (success) {
			copied = true;
			message = COPIED_TEXT;
			buttonTextToShow = COPIED_TEXT;
			setTimeout(() => {
				message = tooltipText;
			}, 750);
		}
	}

	export function clearButtonText() {
		buttonTextToShow = buttonText;
	}
</script>

{#if text}
	<button
		{id}
		use:tooltip={disabled || (copied && visibleText === message)
			? undefined
			: { text: message, placement: tooltipPlacement }}
		onclick={() => copy()}
		{disabled}
		aria-label={visibleText ? undefined : tooltipText}
		onmouseenter={() => {
			buttonTextToShow = buttonText;
			copied = false;
		}}
		class={twMerge(
			buttonText && 'btn btn-soft btn-primary',
			'flex gap-1 text-xs items-center',
			classes?.button
		)}
		type="button"
	>
		{#if noButtonText}
			{#if copied}
				<Check class="size-4" />
			{:else}
				<Copy class="size-4" />
			{/if}
		{:else if showTextLeft}
			{buttonTextToShow}
			<Copy class={twMerge('size-4', clazz)} />
		{:else}
			<Copy class={twMerge('size-4', clazz)} />
			{buttonTextToShow}
		{/if}
	</button>
{/if}
