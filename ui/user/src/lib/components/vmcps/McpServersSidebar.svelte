<script lang="ts">
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import Search from '$lib/components/Search.svelte';
	import Select from '$lib/components/Select.svelte';
	import McpDeprecatedNotice from '$lib/components/mcp/McpDeprecatedNotice.svelte';
	import { m } from '$lib/i18n';
	import type { EntryDrag } from '$lib/runes/vmcps/entryDrag.svelte';
	import { type MCPCatalogEntry } from '$lib/services';
	import { isDeprecatedMCPServer } from '$lib/services/user/mcp';
	import {
		ESTIMATED_ROW_HEIGHT,
		MIN_VIEWPORT_HEIGHT,
		VIRTUAL_LIST_THRESHOLD
	} from '$lib/services/vmcps/constants';
	import {
		buildMcpServerFilterOptions,
		filterMcpServersByCategories,
		matchesQuery,
		MCP_SERVER_SORT_OPTIONS,
		mcpServerHostedUnavailable,
		mcpServerNeedsStaticOAuthConfiguration,
		sortMcpServers,
		type McpServerSortBy
	} from '$lib/services/vmcps/utils';
	import { averageRowHeight, buildRowOffsets, visibleRange } from '$lib/services/vmcps/virtualList';
	import { mcpServersAndEntries, responsive, version } from '$lib/stores';
	import McpServerIcon from './McpServerIcon.svelte';
	import McpServersSettings from './McpServersSettings.svelte';
	import {
		ChevronLeft,
		ChevronsRight,
		CircleAlert,
		GripVertical,
		Plus,
		TriangleAlert
	} from '@lucide/svelte';
	import { untrack } from 'svelte';
	import type { Attachment } from 'svelte/attachments';
	import { SvelteMap } from 'svelte/reactivity';
	import { fly } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		panelEl?: HTMLElement;
		open?: boolean;
		drag: EntryDrag;
		query?: string;
		onSearch: (value: string) => void;
		canCreateEntry?: boolean;
	}

	let {
		panelEl = $bindable(),
		open = $bindable(true),
		drag,
		query = '',
		onSearch,
		canCreateEntry = false
	}: Props = $props();

	let sortBy = $state<McpServerSortBy>('popularity');
	let settings = $state({
		showDeprecatedServers: false,
		filterBy: ''
	});
	const staticOAuthHelp = m.vmcps_static_oauth_help();

	let eligibleEntries = $derived(
		mcpServersAndEntries.current.entries.filter(
			(entry) =>
				entry.manifest.runtime !== 'vmcp' &&
				(settings.showDeprecatedServers || !isDeprecatedMCPServer(entry))
		)
	);
	let filterOptions = $derived(buildMcpServerFilterOptions(eligibleEntries));
	let draggableEntries = $derived(
		sortMcpServers(
			filterMcpServersByCategories(eligibleEntries, settings.filterBy).filter((entry) =>
				query ? matchesQuery(entry, query) : true
			),
			sortBy,
			query
		)
	);

	const rowHeights = new SvelteMap<string, number>();
	let listScrollTop = $state(0);
	let windowHeight = $state(0);
	let start = $state(0);
	let end = $state(VIRTUAL_LIST_THRESHOLD);

	let virtualized = $derived(draggableEntries.length > VIRTUAL_LIST_THRESHOLD);
	let estimatedHeight = $derived(averageRowHeight(rowHeights, ESTIMATED_ROW_HEIGHT));
	let rowOffsets = $derived(
		virtualized
			? buildRowOffsets(
					draggableEntries.map((entry) => entry.id),
					rowHeights,
					estimatedHeight
				)
			: undefined
	);

	let range = $derived.by(() => {
		if (!virtualized) return { start: 0, end: draggableEntries.length };
		const from = Math.min(start, draggableEntries.length);
		return { start: from, end: Math.min(Math.max(end, from), draggableEntries.length) };
	});
	let visibleEntries = $derived(draggableEntries.slice(range.start, range.end));
	let spacerTop = $derived(rowOffsets ? rowOffsets[range.start] : 0);
	let spacerBottom = $derived(
		rowOffsets ? rowOffsets[draggableEntries.length] - rowOffsets[range.end] : 0
	);

	$effect(() => {
		if (drag.started) return;
		if (!rowOffsets) {
			start = 0;
			end = draggableEntries.length;
			return;
		}

		const next = visibleRange({
			offsets: rowOffsets,
			scrollTop: listScrollTop,
			viewportHeight: Math.max(windowHeight, MIN_VIEWPORT_HEIGHT)
		});
		const current = untrack(() => ({ start, end }));
		if (next.start !== current.start) start = next.start;
		if (next.end !== current.end) end = next.end;
	});

	function trackList(node: HTMLElement) {
		let frame = 0;
		const measure = () => {
			frame = 0;
			listScrollTop = -node.getBoundingClientRect().top;
			windowHeight = window.innerHeight;
		};
		const schedule = () => {
			if (frame) return;
			frame = requestAnimationFrame(measure);
		};

		measure();
		window.addEventListener('scroll', schedule, { capture: true, passive: true });
		window.addEventListener('resize', schedule, { passive: true });
		const observer = new ResizeObserver(schedule);
		observer.observe(node);

		return () => {
			if (frame) cancelAnimationFrame(frame);
			window.removeEventListener('scroll', schedule, { capture: true });
			window.removeEventListener('resize', schedule);
			observer.disconnect();
		};
	}

	let rowObserver: ResizeObserver | undefined;
	const observedRows = new WeakMap<Element, string>();

	function measureRow(id: string): Attachment<HTMLElement> {
		return (node) => {
			rowObserver ??= new ResizeObserver((entries) => {
				for (const { target } of entries) {
					const key = observedRows.get(target);
					if (!key) continue;
					const height = (target as HTMLElement).offsetHeight;
					if (height > 0 && rowHeights.get(key) !== height) rowHeights.set(key, height);
				}
			});

			observedRows.set(node, id);
			rowObserver.observe(node);
			return () => {
				observedRows.delete(node);
				rowObserver?.unobserve(node);
			};
		};
	}
</script>

<div
	bind:this={panelEl}
	class={twMerge(
		'bg-base-100 dark:bg-base-200 border-base-300 overflow-y-auto border-l flex',
		responsive.isMobile
			? 'fixed z-40 h-[calc(100dvh-4rem)] w-dvw top-16 right-0'
			: 'static max-h-dvh',
		open ? (responsive.isMobile ? 'w-dvw' : 'w-4xl') : 'w-11'
	)}
>
	{#if !responsive.isMobile}
		<button
			class="group h-full w-8 flex flex-col items-center justify-center gap-16 hover:bg-base-200 dark:hover:bg-base-400/50 transition-colors"
			onclick={() => (open = !open)}
			aria-label={open ? m.vmcps_hide_mcp_servers() : m.vmcps_show_mcp_servers()}
		>
			<ChevronsRight
				class={twMerge(
					'size-3 rotate-0 transition-all opacity-0 group-hover:opacity-100',
					!open && 'rotate-180'
				)}
			/>
			<p class="rotate-90 text-xs font-mono shrink-0 text-nowrap">
				<span class="group-hover:hidden">{m.vmcps_mcp_servers()}</span>
				<span class="hidden group-hover:inline"
					>{open ? m.vmcps_hide_mcp_servers() : m.vmcps_show_mcp_servers()}</span
				>
			</p>
			<ChevronsRight
				class={twMerge(
					'size-3 rotate-0 transition-all opacity-0 group-hover:opacity-100',
					!open && 'rotate-180'
				)}
			/>
		</button>
	{/if}
	<div class="h-full flex flex-col grow" in:fly={{ x: 100, duration: 150 }}>
		{#if open}
			{@render selectionScreen()}
		{/if}
	</div>
</div>

{#snippet selectionScreen()}
	<div
		id="mcp-server-selection-screen"
		class="flex w-full min-w-0 flex-col overflow-y-auto pl-2 pr-2 pb-4"
	>
		<div class="md:sticky z-10 top-0 left-0 w-full bg-base-100 dark:bg-base-200 px-0 py-4">
			{#if responsive.isMobile}
				<div class="fixed p-2 bottom-0 left-0 w-full mb-2 justify-center flex">
					<button class="btn btn-primary" onclick={() => (open = false)}>
						<ChevronLeft class="size-4" />
						{m.vmcps_return_to_designer()}
					</button>
				</div>
			{/if}
			<div class="flex items-center gap-4">
				<Search
					value={query}
					class="text-sm dark:bg-base-100 shadow-inner"
					placeholder={m.vmcps_search_mcp_servers()}
					onChange={onSearch}
				/>
			</div>
			<div class="flex items-center gap-2 mt-2">
				<label
					id="mcp-server-sort-by-label"
					for="mcp-server-sort-by"
					class="flex grow items-center"
				>
					<span
						class="text-sm font-light h-10 shrink-0 px-4 border border-base-300 dark:border-base-100 borded-r-none rounded-l-sm flex items-center justify-center"
					>
						{m.vmcps_sort_by()}
					</span>
					<Select
						id="mcp-server-sort-by"
						options={MCP_SERVER_SORT_OPTIONS}
						bind:selected={sortBy}
						placeholder={m.vmcps_sort_by()}
						ariaLabelledby="mcp-server-sort-by-label"
						class="text-sm bg-base-200 dark:bg-base-100 shadow-inner! rounded-l-none rounded-r-sm"
						classes={{ root: 'w-full', option: 'text-sm' }}
					/>
				</label>
				<McpServersSettings bind:settings {filterOptions} />
			</div>
		</div>
		{#if draggableEntries.length > 0}
			<div class="flex flex-col">
				{#if canCreateEntry}
					<div class="pb-1 w-full">
						{@render createEntryButton()}
					</div>
				{/if}
				<div
					class="flex flex-col"
					style:padding-top="{spacerTop}px"
					style:padding-bottom="{spacerBottom}px"
					{@attach trackList}
				>
					{#each visibleEntries as entry (entry.id)}
						<div
							class="pb-1 w-full"
							use:tooltip={mcpServerHostedUnavailable(entry, version.current.engine)
								? { text: m.mcps_remote_only_hosted_unavailable(), placement: 'left' }
								: mcpServerNeedsStaticOAuthConfiguration(entry)
									? { text: staticOAuthHelp, placement: 'left' }
									: undefined}
							{@attach measureRow(entry.id)}
						>
							{#if responsive.isMobile}
								{@render mobileServerCard(entry)}
							{:else}
								{@render serverCard(entry)}
							{/if}
						</div>
					{/each}
				</div>
			</div>
		{:else if eligibleEntries.length === 0 && canCreateEntry}
			<div class="flex flex-col">
				{@render createEntryButton()}
			</div>
		{:else}
			<p class="text-muted-content text-xs italic" role="status">
				{m.vmcps_no_mcp_servers_available()}
			</p>
		{/if}
	</div>
{/snippet}

{#snippet createEntryButton()}
	<button
		id="mcp-create-catalog-entry-button"
		type="button"
		class={twMerge(
			'group w-full bg-base-100 dark:bg-base-200 border-dashed flex touch-none cursor-grab items-center rounded-lg border border-base-300 dark:border-base-400 transition-[transform,box-shadow,opacity] duration-150 select-none',
			'hover:bg-base-300 dark:hover:bg-base-100 border-base-300 dark:border-base-400',
			drag.isDraggingNewEntry && 'cursor-grabbing opacity-30',
			drag.disabled && 'cursor-default'
		)}
		aria-label={m.vmcps_create_entry_aria()}
		onpointerdown={(event) => drag.pointerDown(event)}
		onkeydown={(event) => {
			if (event.key !== 'Enter' && event.key !== ' ') return;
			event.preventDefault();
			drag.activate();
		}}
	>
		<div class="shrink-0 pl-3">
			<GripVertical class="size-3" />
		</div>
		<div class="flex gap-2 grow h-full px-3 py-2 items-center">
			<div class="bg-primary/10 text-primary rounded-md p-2 shrink-0">
				<Plus class="size-5" />
			</div>
			<p
				class="inline items-center gap-0.5 text-center text-xs font-medium text-muted-content group-hover:text-base-content"
			>
				{m.vmcps_add_new_mcp_server()}
			</p>
		</div>
	</button>
{/snippet}

{#snippet mobileServerCard(entry: MCPCatalogEntry)}
	{@const needsConfiguration = mcpServerNeedsStaticOAuthConfiguration(entry)}
	{@const blocked = needsConfiguration || mcpServerHostedUnavailable(entry, version.current.engine)}
	<button
		id={`mcp-server-card-${entry.id}`}
		type="button"
		class={twMerge(
			'w-full bg-base-100 dark:bg-base-200 flex cursor-pointer items-center rounded-lg border border-base-300 dark:border-base-400 transition-[transform,box-shadow,opacity] duration-150 select-none',
			'hover:bg-base-300 dark:hover:bg-base-100 border-base-300 dark:border-base-400',
			blocked && 'cursor-not-allowed hover:bg-base-100 dark:hover:bg-base-200'
		)}
		disabled={blocked}
		aria-label={needsConfiguration
			? m.vmcps_requires_admin_configuration_named({
					name: entry.manifest.name ?? m.vmcps_mcp_server_lower()
				})
			: m.vmcps_click_to_view_named({ name: entry.manifest.name ?? m.vmcps_server_lower() })}
		onclick={() => drag.activate(entry)}
	>
		<div class="flex gap-2 grow h-full px-3 py-2 items-center relative">
			{#if isDeprecatedMCPServer(entry)}
				<div
					class="badge badge-xs absolute top-1 right-1 badge-warning badge-soft bg-warning/10 border-transparent rounded-sm p-1"
					aria-label={m.vmcps_server_deprecated()}
				>
					<TriangleAlert class="size-3" />
				</div>
			{/if}
			<div class="relative shrink-0">
				<McpServerIcon icon={entry.manifest.icon} classes={{ root: blocked ? 'opacity-50' : '' }} />
				{#if needsConfiguration}
					<span
						class="absolute -bottom-1 -right-1 rounded-full bg-base-100 dark:bg-base-200"
						aria-label={m.vmcps_admin_configuration_required()}
					>
						<CircleAlert class="size-4 text-warning" aria-hidden="true" />
					</span>
				{/if}
			</div>
			<div class={twMerge('flex flex-col gap-0.5 text-left', blocked && 'opacity-50')}>
				<p class="line-clamp-1 text-xs font-medium">
					{entry.manifest.name}
					{#each entry.manifest.metadata?.categories?.split(',') as category (category)}
						<span
							class="badge badge-xs badge-outline border-base-300 bg-base-300/30 dark:bg-base-400/30 dark:border-base-400 rounded-sm p-1 font-light mx-0.5"
						>
							{category}
						</span>
					{/each}
				</p>
				<p class="text-muted-content text-xs font-light line-clamp-2 tracking-tight">
					{entry.manifest.shortDescription ||
						entry.manifest.description ||
						m.vmcps_no_description()}
				</p>
			</div>
		</div>
	</button>
{/snippet}

{#snippet serverCard(entry: MCPCatalogEntry)}
	{@const needsConfiguration = mcpServerNeedsStaticOAuthConfiguration(entry)}
	{@const blocked = needsConfiguration || mcpServerHostedUnavailable(entry, version.current.engine)}
	{@const dragging = drag.isDragging(entry)}
	{@const previewTools = (entry.manifest.toolPreview ?? []).slice(0, 3)}
	{#snippet previewPopover()}
		<div class="flex flex-col gap-2 text-left p-1">
			<div class="flex items-center gap-1">
				{#if entry.manifest.icon}
					<img
						src={entry.manifest.icon}
						alt=""
						width="20"
						height="20"
						loading="lazy"
						decoding="async"
						class="size-5 icon shrink-0"
					/>
				{/if}
				<p class="text-sm font-semibold">
					{entry.manifest.name}
				</p>
				{#if isDeprecatedMCPServer(entry)}
					<McpDeprecatedNotice deprecated />
				{/if}
			</div>

			{#if previewTools.length > 0}
				<div class="divider my-0 text-xs">{m.vmcps_example_tools()}</div>
				<ul class="flex flex-col gap-2">
					{#each previewTools as tool (tool.id || tool.name)}
						<li>
							<p class="text-xs font-semibold">{tool.name}</p>
							{#if tool.description}
								<p class="text-muted-content line-clamp-1 font-light text-xs">{tool.description}</p>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}

			<div class="divider my-0"></div>

			<p class="text-muted-content text-xs font-light text-center">
				{m.vmcps_click_to_view_details()}
			</p>
		</div>
	{/snippet}

	<button
		id={`mcp-server-card-${entry.id}`}
		type="button"
		class={twMerge(
			'w-full bg-base-100 dark:bg-base-200 flex touch-none cursor-grab items-center rounded-lg border border-base-300 dark:border-base-400 transition-[transform,box-shadow,opacity] duration-150 select-none',
			'hover:bg-base-300 dark:hover:bg-base-100 border-base-300 dark:border-base-400',
			dragging && 'cursor-grabbing opacity-30',
			drag.disabled && 'cursor-default',
			blocked && 'cursor-not-allowed hover:bg-base-100 dark:hover:bg-base-200'
		)}
		disabled={blocked}
		aria-label={needsConfiguration
			? m.vmcps_requires_admin_configuration_named({
					name: entry.manifest.name ?? m.vmcps_mcp_server_lower()
				})
			: m.vmcps_view_details_or_drag_named({ name: entry.manifest.name ?? m.vmcps_server_lower() })}
		use:tooltip={dragging || blocked
			? undefined
			: (entry.manifest.toolPreview?.length ?? 0) > 0
				? {
						snippet: previewPopover,
						placement: 'left',
						classes: ['max-w-xs', 'z-above-dialog', 'text-left', 'tooltip-surface']
					}
				: undefined}
		onpointerdown={(event) => drag.pointerDown(event, entry)}
		onkeydown={(event) => {
			if (event.key !== 'Enter' && event.key !== ' ') return;
			event.preventDefault();
			drag.activate(entry);
		}}
	>
		<div class={twMerge('shrink-0 pl-3', blocked && 'opacity-50')}>
			<GripVertical class="size-3" />
		</div>
		<div class="flex gap-2 grow h-full px-3 py-2 items-center relative">
			{#if isDeprecatedMCPServer(entry)}
				<div
					class="badge badge-xs absolute top-1 right-1 badge-warning badge-soft bg-warning/10 border-transparent rounded-sm p-1"
					aria-label={m.vmcps_server_deprecated()}
				>
					<TriangleAlert class="size-3" />
				</div>
			{/if}
			<div class="relative shrink-0">
				<McpServerIcon icon={entry.manifest.icon} classes={{ root: blocked ? 'opacity-50' : '' }} />
				{#if needsConfiguration}
					<span
						class="absolute -bottom-1 -right-1 rounded-full bg-base-100 dark:bg-base-200"
						aria-label={m.vmcps_admin_configuration_required()}
					>
						<CircleAlert class="size-4 text-warning" aria-hidden="true" />
					</span>
				{/if}
			</div>
			<div class={twMerge('flex flex-col gap-0.5 text-left', blocked && 'opacity-50')}>
				<p class="line-clamp-1 text-xs font-medium">
					{entry.manifest.name}
					{#each entry.manifest.metadata?.categories?.split(',') as category (category)}
						<span
							class="badge badge-xs badge-outline border-base-300 bg-base-300/30 dark:bg-base-400/30 dark:border-base-400 rounded-sm p-1 font-light mx-0.5"
						>
							{category}
						</span>
					{/each}
				</p>
				<p class="text-muted-content text-xs font-light line-clamp-2 tracking-tight">
					{entry.manifest.shortDescription ||
						entry.manifest.description ||
						m.vmcps_no_description()}
				</p>
			</div>
		</div>
	</button>
{/snippet}
