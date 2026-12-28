<script lang="ts">
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import Confirm from '$lib/components/Confirm.svelte';
	import ResponsiveDialog from '$lib/components/ResponsiveDialog.svelte';
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import Table from '$lib/components/table/Table.svelte';
	import { PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { m } from '$lib/i18n';
	import { AdminService, type MCPCatalog } from '$lib/services';
	import { isWebURL } from '$lib/url';
	import { TriangleAlert, Link2, Pencil, Trash2, Info } from '@lucide/svelte';
	import { fade, slide } from 'svelte/transition';

	interface Props {
		catalog?: MCPCatalog;
		readonly?: boolean;
		onSync?: () => void;
		onEdit?: (url: string, index: number) => void;
		query?: string;
		syncing?: boolean;
	}
	let { catalog = $bindable(), readonly, onSync, onEdit, query }: Props = $props();

	let deletingSource = $state<{
		type: 'single' | 'multi';
		source?: string;
	}>();
	let selected = $state<string[]>([]);
	let deleting = $state(false);

	let syncError = $state<{ url: string; error: string }>();
	let syncErrorDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let tableData = $derived(
		catalog?.sourceURLs
			?.map((url) => ({ id: url, url }))
			?.filter((item) => item.url.toLowerCase().includes(query?.toLowerCase() ?? '')) ?? []
	);
</script>

<div class="flex flex-col gap-2" in:fade={{ duration: PAGE_TRANSITION_DURATION }}>
	{#if catalog?.isSyncing}
		<div class="notification-info p-3 text-sm font-light" transition:slide={{ axis: 'y' }}>
			<div class="flex items-center gap-3">
				<Info class="size-6" />
				<div>{m.mcps_syncing_git_repos()}</div>
			</div>
		</div>
	{/if}
	{#if catalog?.sourceURLs && catalog.sourceURLs.length > 0 && catalog.id}
		<Table
			data={tableData}
			fields={['url']}
			headers={[
				{
					property: 'url',
					title: m.core_col_url()
				}
			]}
			noDataMessage={m.mcps_sources_no_git_source_urls_added()}
			tableSelectActions={readonly ? undefined : selectionActions}
			setRowClasses={(d) => {
				if (catalog?.syncErrors?.[d.url]) {
					return 'bg-warning/10';
				}
				return '';
			}}
			classes={{
				root: 'rounded-none rounded-b-md shadow-none'
			}}
		>
			{#snippet actions(d)}
				{#if !readonly}
					{#if onEdit}
						<IconButton
							onclick={() => {
								const index = catalog?.sourceURLs?.indexOf(d.url) ?? -1;
								onEdit(d.url, index);
							}}
						>
							<Pencil class="size-4" />
						</IconButton>
					{/if}
					<IconButton
						variant="danger"
						onclick={() => {
							deletingSource = { type: 'single', source: d.url };
						}}
					>
						<Trash2 class="size-4" />
					</IconButton>
				{/if}
			{/snippet}
			{#snippet onRenderColumn(property, d)}
				{#if property === 'url'}
					<div class="flex items-center gap-2">
						{#if isWebURL(d.url)}
							<a href={d.url} target="_blank" rel="noopener noreferrer external" class="text-link">
								{d.url}
							</a>
						{:else}
							<p>{d.url}</p>
						{/if}
						{#if catalog?.syncErrors?.[d.url]}
							<button
								onclick={() => {
									syncError = {
										url: d.url,
										error: catalog?.syncErrors?.[d.url] ?? ''
									};
									syncErrorDialog?.open();
								}}
								use:tooltip={{
									text: m.mcps_sources_issue_click_details(),
									classes: ['wrap-break-word']
								}}
							>
								<TriangleAlert class="size-4 text-warning" />
							</button>
						{/if}
						{#if catalog?.skippedHostedEntries?.[d.url]}
							{@const hostedSkipped = m.mcps_sources_hosted_entries_skipped({
								count: catalog.skippedHostedEntries[d.url]
							})}
							<span
								role="img"
								aria-label={hostedSkipped}
								use:tooltip={{ text: hostedSkipped, classes: ['wrap-break-word'] }}
							>
								<Info class="size-4 text-muted-content" />
							</span>
						{/if}
					</div>
				{/if}
			{/snippet}
		</Table>
	{:else}
		<div class="my-12 flex w-md flex-col items-center gap-4 self-center text-center">
			<Link2 class="text-muted-content size-24 opacity-25" />
			<h4 class="text-muted-content text-lg font-semibold">
				{m.mcps_sources_no_git_source_urls()}
			</h4>
			<p class="text-muted-content text-sm font-light">
				{m.mcps_sources_no_git_source_urls_line1()} <br />
				{m.mcps_sources_no_git_source_urls_line2()}
			</p>
		</div>
	{/if}
</div>

{#snippet selectionActions(currentSelected: Record<string, { url: string }>)}
	<div class="flex grow items-center justify-end gap-2 px-4 py-2">
		<button
			class="btn btn-secondary flex items-center gap-1 text-sm font-normal"
			onclick={() => {
				selected = Object.values(currentSelected).map((d) => d.url);
				deletingSource = { type: 'multi' };
			}}
		>
			<Trash2 class="size-4" />
			{m.core_delete()}
		</button>
	</div>
{/snippet}

<Confirm
	msg={deletingSource?.type === 'single'
		? m.mcps_sources_delete_source_url()
		: m.mcps_sources_delete_selected_source_urls()}
	note={deletingSource?.type === 'single'
		? m.mcps_sources_delete_source_url_note()
		: m.mcps_sources_delete_selected_source_urls_note()}
	show={Boolean(deletingSource)}
	onsuccess={async () => {
		if (!deletingSource || !catalog) {
			return;
		}

		deleting = true;
		const deletingURLs =
			deletingSource.type === 'single' && deletingSource.source
				? [deletingSource.source]
				: selected;
		const sourceURLGitCredentialIDs = { ...(catalog.sourceURLGitCredentialIDs ?? {}) };
		for (const url of deletingURLs) {
			delete sourceURLGitCredentialIDs[url];
		}
		let response;
		if (deletingSource.type === 'single') {
			response = await AdminService.updateMCPCatalog(catalog.id, {
				...catalog,
				sourceURLs: catalog.sourceURLs?.filter((url) => url !== deletingSource!.source),
				sourceURLGitCredentialIDs
			});
		} else {
			response = await AdminService.updateMCPCatalog(catalog.id, {
				...catalog,
				sourceURLs: catalog.sourceURLs?.filter((url) => !selected.includes(url)),
				sourceURLGitCredentialIDs
			});
		}
		await onSync?.();
		catalog = response;
		deletingSource = undefined;
		deleting = false;
	}}
	oncancel={() => (deletingSource = undefined)}
	loading={deleting}
/>

<ResponsiveDialog
	title={m.mcps_sources_git_source_url_sync()}
	bind:this={syncErrorDialog}
	class="md:w-2xl"
>
	<div class="mb-4 flex flex-col gap-4">
		<div class="notification-alert flex flex-col gap-2">
			<div class="flex items-center gap-2">
				<TriangleAlert class="size-6 shrink-0 self-start text-warning" />
				<p class="my-0.5 flex flex-col text-sm font-semibold">
					{m.mcps_sources_issue_fetching_source_url()}
				</p>
			</div>
			<span class="text-sm font-light break-all">{syncError?.error}</span>
		</div>
	</div>
</ResponsiveDialog>
