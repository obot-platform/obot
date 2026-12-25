<script lang="ts">
	import TweenedMetric from '$lib/components/TweenedMetric.svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		label: string;
		value: number | string | undefined;
		format?: (n: number) => string;
		/** Highlights the number when it needs attention. */
		tone?: 'error' | 'warning';
		/** Merged over the default number styling, so a stat can be smaller text. */
		valueClass?: string;
		/** Muted text shown after the value, e.g. a license limit. */
		suffix?: string;
		class?: string;
	}

	let { label, value, format, tone, valueClass, suffix, class: klass }: Props = $props();
</script>

<div class={twMerge('flex min-w-0 flex-col items-center justify-center gap-1.5 px-3 py-2', klass)}>
	<div
		class="w-full truncate text-center text-[9px] font-medium tracking-wider text-base-content/75 uppercase"
		title={label}
	>
		{label}
	</div>
	<div
		class={twMerge(
			'text-xl leading-none font-semibold tracking-tight tabular-nums',
			typeof value === 'string' && 'w-full truncate',
			tone === 'error' && value ? 'text-error' : '',
			tone === 'warning' && value ? 'text-warning' : '',
			valueClass
		)}
	>
		{#if typeof value === 'number'}
			<TweenedMetric target={value} {format} />
		{:else if value}
			{value}
		{:else}
			<span class="text-muted-content">—</span>
		{/if}{#if suffix}<span class="pl-1 text-sm font-normal text-muted-content">{suffix}</span>{/if}
	</div>
</div>
