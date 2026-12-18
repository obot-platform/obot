<script lang="ts">
	import { m } from '$lib/i18n';
	import { resolve } from '$lib/url';
	import HubStat from './HubStat.svelte';
	import type { LoadStatus } from './hub.svelte';
	import { ChevronRight, CircleAlert, Ellipsis, TriangleAlert } from '@lucide/svelte';
	import type { Component, ComponentProps, Snippet } from 'svelte';
	import { fade } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	export interface HubAttention {
		text: string;
		href: string;
		tone: 'error' | 'warning';
	}

	export type HubStatProps = ComponentProps<typeof HubStat>;

	interface Props {
		id: string;
		title: string;
		description: string;
		/** Time frame the card's numbers cover, e.g. "This week". */
		badge?: string;
		icon: Component;
		href: string;
		status: LoadStatus;
		attention?: HubAttention;
		/** Headline numbers shown in a row at the top of the card body. */
		stats?: HubStatProps[];
		links?: { label: string; href: string }[];
		class?: string;
		children?: Snippet;
	}

	let {
		id,
		title,
		description,
		badge,
		icon: Icon,
		href,
		status,
		attention,
		stats = [],
		links = [],
		class: klass,
		children
	}: Props = $props();

	const titleId = $derived(`hub-card-${id}`);

	const LINK_GAP = 6; // matches gap-1.5
	const linkClass =
		'group rounded-md bg-base-200 px-2 py-1 text-[11px] font-medium text-base-content/80 transition-colors hover:bg-base-300 hover:text-base-content dark:bg-base-300 dark:hover:bg-base-400 flex items-center gap-1';
	const moreButtonClass =
		'flex items-center rounded-md bg-base-200 px-2 py-1 text-base-content/80 transition-colors hover:bg-base-300 hover:text-base-content dark:bg-base-300 dark:hover:bg-base-400';

	let expanded = $state(false);
	let navWidth = $state(0);
	let measureWidth = $state(0);
	let measureEl = $state<HTMLElement>();
	let fitCount = $state(Number.POSITIVE_INFINITY);

	$effect(() => {
		void [links, navWidth, measureWidth];
		if (!measureEl || navWidth === 0) return;

		const kids = Array.from(measureEl.children) as HTMLElement[];
		const widths = kids.slice(0, -1).map((el) => el.offsetWidth);
		const moreWidth = kids.at(-1)?.offsetWidth ?? 0;

		const totalWidth = widths.reduce((sum, w) => sum + w, 0) + LINK_GAP * (widths.length - 1);
		if (totalWidth <= navWidth) {
			fitCount = widths.length;
			return;
		}

		let used = moreWidth;
		let count = 0;
		for (const w of widths) {
			used += w + LINK_GAP;
			if (used > navWidth) break;
			count++;
		}
		fitCount = Math.max(count, 1);
	});

	const overflowing = $derived(fitCount < links.length);
	const visibleLinks = $derived(expanded || !overflowing ? links : links.slice(0, fitCount));
</script>

{#if status !== 'off' && status !== 'hidden'}
	<section
		class={twMerge('paper hub-card h-full gap-4 p-4 @container/hub-card', klass)}
		aria-labelledby={titleId}
		data-testid={`hub-card-${id}`}
	>
		<a href={resolve(href)}>
			<header
				class="group flex items-center justify-between gap-3 p-2 rounded-sm -m-2 hover:bg-base-200 dark:hover:bg-base-300 transition-colors"
			>
				<div class="flex items-start gap-3">
					<div
						class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary"
					>
						<Icon class="size-5" />
					</div>
					<div class="min-w-0 grow">
						<h3 id={titleId} class="flex items-center text-base font-semibold leading-tight">
							<span class="inline-flex items-center gap-1 hover:text-primary transition-colors">
								{title}
							</span>

							<ChevronRight
								class="size-4 text-muted-content opacity-0 transition-all group-hover:translate-x-0.5 group-hover:opacity-100"
							/>
						</h3>
						<p class="text-xs text-base-content font-light mt-0.5 truncate text-wrap line-clamp-1">
							{description}
						</p>
					</div>
				</div>
				<div class="flex flex-col shrink-0 items-end gap-1 self-start">
					{#if badge}
						<span
							class="rounded-full bg-base-300 px-2 py-0.5 text-[10px] font-medium whitespace-nowrap text-base-content/80 dark:bg-base-400"
						>
							{badge}
						</span>
					{/if}
				</div>
			</header>
		</a>

		<div class="flex grow flex-col gap-3">
			{#if status === 'loading'}
				<div
					class="grid grid-cols-3 gap-3 rounded-lg bg-base-300 px-3 py-3"
					role="status"
					aria-label={m.dashboard_hub_loading()}
				>
					{#each [0, 1, 2] as i (i)}
						<div class="flex flex-col gap-2">
							<div class="skeleton h-3 w-2/3 rounded"></div>
							<div class="skeleton h-6 w-1/2 rounded"></div>
						</div>
					{/each}
				</div>
				<div class="skeleton h-4 w-full rounded"></div>
			{:else if status === 'error'}
				<p class="text-xs text-muted-content">{m.dashboard_hub_unavailable()}</p>
			{:else}
				<div class="flex flex-col gap-3" in:fade={{ duration: 150 }}>
					{#if stats.length > 0}
						<div
							class={[
								'grid grid-cols-1 divide-y divide-base-300 rounded-lg bg-base-200/50 dark:bg-base-300/50 py-2 dark:divide-base-400',
								'@xs/hub-card:divide-y-0 @xs/hub-card:divide-x',
								stats.length === 1
									? '@xs/hub-card:grid-cols-1'
									: stats.length === 2
										? '@xs/hub-card:grid-cols-2'
										: '@xs/hub-card:grid-cols-3'
							]}
						>
							{#each stats as stat (stat.label)}
								<HubStat {...stat} />
							{/each}
						</div>
					{/if}
					{@render children?.()}
					{#if attention}
						<a
							href={resolve(attention.href)}
							class={twMerge(
								'flex items-center gap-2 rounded-md px-3 py-2 text-xs font-medium transition-colors',
								attention.tone === 'error'
									? 'bg-error/10 text-error hover:bg-error/15'
									: 'bg-warning/15 text-base-content hover:bg-warning/25'
							)}
						>
							{#if attention.tone === 'error'}
								<CircleAlert class="size-4 shrink-0" />
							{:else}
								<TriangleAlert class="size-4 shrink-0 text-warning" />
							{/if}
							<span class="min-w-0 grow truncate">{attention.text}</span>
							<ChevronRight class="size-3.5 shrink-0" />
						</a>
					{/if}
				</div>
			{/if}
		</div>

		{#if links.length > 0}
			<div class="relative border-t border-base-300 pt-3">
				<nav class="flex flex-wrap gap-1.5" aria-label={title} bind:clientWidth={navWidth}>
					{#each visibleLinks as link (link.href)}
						<a href={resolve(link.href)} class={linkClass}>
							{link.label}
							<ChevronRight
								class="size-3.5 shrink-0 group-hover:translate-x-0.5 transition-transform"
							/>
						</a>
					{/each}
					{#if overflowing}
						<button
							type="button"
							class={moreButtonClass}
							aria-expanded={expanded}
							aria-label={expanded
								? m.dashboard_hub_links_show_less()
								: m.dashboard_hub_links_show_more()}
							title={expanded
								? m.dashboard_hub_links_show_less()
								: m.dashboard_hub_links_show_more()}
							onclick={() => (expanded = !expanded)}
						>
							<Ellipsis class="size-3.5" />
						</button>
					{/if}
				</nav>

				<!-- Invisible, out-of-flow copy of the links used only to measure their widths. -->
				<div
					class="pointer-events-none invisible absolute top-0 left-0 flex h-0 w-max gap-1.5 overflow-hidden whitespace-nowrap"
					aria-hidden="true"
					inert
					bind:this={measureEl}
					bind:clientWidth={measureWidth}
				>
					{#each links as link (link.href)}
						<span class={linkClass}>
							{link.label}
							<ChevronRight class="size-3.5 shrink-0" />
						</span>
					{/each}
					<span class={moreButtonClass}><Ellipsis class="size-3.5" /></span>
				</div>
			</div>
		{/if}
	</section>
{/if}
