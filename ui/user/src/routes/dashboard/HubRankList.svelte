<script lang="ts">
	import { MonitorCheck, PencilRuler, Server } from '@lucide/svelte';

	export type HubRankIcon = 'server' | 'client' | 'mcp' | 'skill';

	export interface HubRankItem {
		key: string;
		name: string;
		valueLabel: string;
		percentLabel: string;
		share: number;
		iconUrl?: string;
		iconClass?: string;
		icon?: HubRankIcon;
		letter?: string;
		badge?: string;
	}

	interface Props {
		title: string;
		caption: string;
		items: HubRankItem[];
		ranked?: boolean;
		icons?: boolean;
	}

	let { title, caption, items, ranked = false, icons = true }: Props = $props();

	const shareWidth = (share: number) => `${Math.min(100, Math.max(0, share))}%`;
</script>

<div
	class="flex flex-col gap-3 rounded-lg shadow-xs border border-base-200 p-4 dark:border-base-300"
>
	<div class="flex items-baseline justify-between gap-3">
		<h4 class="text-[11px] font-medium tracking-wider text-base-content/70 uppercase">{title}</h4>
		<p class="shrink-0 text-[11px] text-muted-content">{caption}</p>
	</div>
	<ol class="flex flex-col gap-3">
		{#each items as item, index (item.key)}
			<li
				class={[
					'grid items-center gap-x-2',
					!icons
						? 'grid-cols-[minmax(0,1fr)_auto]'
						: ranked
							? 'grid-cols-[auto_auto_minmax(0,1fr)_auto]'
							: 'grid-cols-[auto_minmax(0,1fr)_auto]'
				]}
			>
				{#if ranked}
					<span class="row-span-2 text-xs text-muted-content tabular-nums">{index + 1}</span>
				{/if}
				{#if icons}
					{#if item.iconUrl}
						<div class="icon row-span-2 size-7 shrink-0">
							<img src={item.iconUrl} alt="" class={['size-4 object-contain', item.iconClass]} />
						</div>
					{:else if item.icon === 'server'}
						<div class="icon row-span-2 size-7 shrink-0">
							<MonitorCheck class="size-4" />
						</div>
					{:else if item.icon === 'skill'}
						<div class="icon row-span-2 size-7 shrink-0">
							<PencilRuler class="size-4" />
						</div>
					{:else if item.letter}
						<div class="icon row-span-2 size-7 shrink-0 text-xs font-semibold">
							{item.letter}
						</div>
					{:else}
						<div class="icon row-span-2 size-7 shrink-0">
							<Server class="size-4" />
						</div>
					{/if}
				{/if}
				<span class="flex min-w-0 items-center gap-1.5">
					<span class="truncate text-sm font-medium" title={item.name}>{item.name}</span>
					{#if item.badge}
						<span
							class="shrink-0 rounded-md bg-base-200 px-1.5 py-0.5 text-[10px] font-medium text-base-content/70 dark:bg-base-300"
						>
							{item.badge}
						</span>
					{/if}
				</span>
				<span class="text-right text-sm font-semibold tabular-nums">{item.valueLabel}</span>
				<div class="h-1 overflow-hidden rounded-full bg-base-300 dark:bg-base-400">
					<div class="h-full rounded-full bg-primary" style:width={shareWidth(item.share)}></div>
				</div>
				<span class="text-right text-[11px] text-muted-content tabular-nums"
					>{item.percentLabel}</span
				>
			</li>
		{/each}
	</ol>
</div>
