<script lang="ts">
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import Table from '$lib/components/table/Table.svelte';
	import { m } from '$lib/i18n';
	import { stripMarkdownToText } from '$lib/markdown';
	import { type SystemMCPServerCatalogEntry } from '$lib/services';
	import { version } from '$lib/stores';
	import { formatTimeAgo } from '$lib/time';
	import { StepForward } from '@lucide/svelte';

	interface Props {
		query: string;
		entries: SystemMCPServerCatalogEntry[];
		onSelect?: (entry: SystemMCPServerCatalogEntry) => void;
	}

	let { query, entries: systemCatalogEntries, onSelect }: Props = $props();
	// The "none" runtime backend runs no workloads, so a built-in filter with a hosted server cannot run.
	let remoteOnly = $derived(version.current.engine === 'none');
	let builtInFiltersData = $derived(
		systemCatalogEntries.map((entry) => {
			return {
				...entry,
				name: entry.manifest.name,
				unavailable: remoteOnly && !['remote', 'builtin'].includes(entry.manifest.runtime)
			};
		})
	);

	function select(entry: (typeof builtInFiltersData)[number]) {
		if (!entry.unavailable) onSelect?.(entry);
	}
	let filteredBuiltInFiltersData = $derived.by(() =>
		builtInFiltersData.filter((entry) =>
			entry.manifest.name?.toLowerCase().includes(query.toLowerCase())
		)
	);
</script>

{#if filteredBuiltInFiltersData.length > 1}
	<Table
		data={filteredBuiltInFiltersData}
		fields={['name', 'created']}
		headers={[
			{ title: m.core_name(), property: 'name' },
			{ title: m.core_col_created(), property: 'created' }
		]}
		filterable={['name']}
		onClickRow={select}
		setRowClasses={(d) => (d.unavailable ? 'opacity-50 cursor-not-allowed' : '')}
		sortable={['name', 'status', 'type', 'created']}
		noDataMessage={m.mcps_filters_no_built_in_servers()}
	>
		{#snippet onRenderColumn(property, d)}
			{#if property === 'name'}
				<div class="flex min-w-0 flex-col gap-1 py-1">
					<p class="flex items-center gap-2">
						{d.name}
					</p>
					<p class="text-sm font-light text-muted-content whitespace-normal line-clamp-3">
						{d.unavailable
							? m.mcps_remote_only_hosted_unavailable()
							: d.manifest.shortDescription || stripMarkdownToText(d.manifest.description)}
					</p>
				</div>
			{:else if property === 'created'}
				{formatTimeAgo(d.created).relativeTime}
			{:else}
				{d[property as keyof typeof d]}
			{/if}
		{/snippet}
		{#snippet actions()}
			<IconButton class="hover:dark:bg-base-100/50">
				<StepForward class="size-4 text-muted-content" />
			</IconButton>
		{/snippet}
	</Table>
{:else if filteredBuiltInFiltersData.length > 0}
	<div class="p-4 md:p-0">
		<button
			class="p-4 rounded-sm flex items-center gap-6 justify-between bg-base-100 dark:bg-base-200 shadow-md transition-colors duration-300 hover:bg-base-300 dark:hover:bg-base-300 disabled:cursor-not-allowed disabled:opacity-50"
			disabled={filteredBuiltInFiltersData[0].unavailable}
			onclick={() => select(filteredBuiltInFiltersData[0])}
		>
			<p class="flex flex-col gap-1 text-left">
				<span class="text-base font-semibold">{filteredBuiltInFiltersData[0].name}</span>
				<span class="text-sm font-light text-muted-content line-clamp-3">
					{filteredBuiltInFiltersData[0].unavailable
						? m.mcps_remote_only_hosted_unavailable()
						: stripMarkdownToText(filteredBuiltInFiltersData[0].manifest.description)}
				</span>
			</p>
			<StepForward class="size-4 shrink-0 text-muted-content" />
		</button>
	</div>

	<div class="text-muted-content text-sm font-light mt-4 text-center italic">
		{m.mcps_filters_more_coming_soon()}
	</div>
{/if}
