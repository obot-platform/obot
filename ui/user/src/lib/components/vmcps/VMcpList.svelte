<script lang="ts">
	import { page } from '$app/state';
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import Confirm from '$lib/components/Confirm.svelte';
	import DotDotDot from '$lib/components/DotDotDot.svelte';
	import Table, { type InitSort } from '$lib/components/table/Table.svelte';
	import { m } from '$lib/i18n';
	import { stripMarkdownToText } from '$lib/markdown';
	import { vmcpItemContext } from '$lib/runes/vmcps/vmcpItem.svelte';
	import { UserService, type OrgUser, type VMCP, type VMCPInstance } from '$lib/services';
	import { MCP_CONNECTION_INVALID_LICENSE_MESSAGE } from '$lib/services/user/constants';
	import { VMCP_STATUS_FILTER_OPTIONS } from '$lib/services/vmcps/constants';
	import type {
		VMcpComponentView,
		VMcpConnectOptions,
		VMcpListSettings,
		VMcpSortBy
	} from '$lib/services/vmcps/types';
	import {
		getDisplayListText,
		getVMcpCreator,
		parseSelectedFilterIds,
		vmcpMatchesStatusFilter
	} from '$lib/services/vmcps/utils';
	import { notifications, profile, responsive, version, vmcpInstances } from '$lib/stores';
	import { clearUrlParams, goto, setSortUrlParams, setUrlParamAndUpdateUrl } from '$lib/url';
	import { connectionsBlocked, getUserDisplayName } from '$lib/utils';
	import IconButton from '../primitives/IconButton.svelte';
	import McpServerIcon from './McpServerIcon.svelte';
	import VMcpActions from './VMcpActions.svelte';
	import VMcpCard from './VMcpCard.svelte';
	import VMcpCatalogSyncedIndicator from './VMcpCatalogSyncedIndicator.svelte';
	import VMcpIcon from './VMcpIcon.svelte';
	import VMcpMenuActions from './VMcpMenuActions.svelte';
	import VMcpStatusBadge from './VMcpStatusBadge.svelte';
	import { Ellipsis, MessageCircle, Plug, Trash2 } from '@lucide/svelte';
	import { untrack, type Snippet } from 'svelte';

	interface Props {
		items: VMCP[];
		filterItems?: VMCP[];
		components: (vmcp: VMCP) => VMcpComponentView[];
		onDelete?: (vmcp: VMCP) => void;
		onDeleted?: (vmcp: VMCP) => void;
		onUpdate?: (vmcp: VMCP) => void;
		noDataContent?: Snippet;
		usersMap: Map<string, OrgUser>;
		variant?: 'grid' | 'table';
		isSelectMode?: boolean;
		initSort?: InitSort;
		filters?: VMcpListSettings;
		onFilterChange?: (property: keyof VMcpListSettings, values: string[]) => void;
		onSort?: (property: VMcpSortBy, direction: 'asc' | 'desc') => void;
	}

	let {
		items: initialItems,
		filterItems,
		components,
		onDelete,
		onDeleted,
		onUpdate,
		noDataContent,
		usersMap,
		variant = 'grid',
		initSort,
		filters,
		onFilterChange,
		onSort
	}: Props = $props();

	let items = $derived(initialItems.map(translateItem));
	let filterRows = $derived((filterItems ?? initialItems).map(translateItem));
	let overflowHiddenById = $state<Record<string, number>>({});
	let vmcpActions = $state<ReturnType<typeof VMcpActions>>();
	let tableRef = $state<ReturnType<typeof Table>>();
	let pendingBulkDelete = $state<VMCP[]>();
	let bulkDeleting = $state(false);

	let selectMode = $state(false);
	let selected = $state<Record<string, Item>>({});
	let selectedCount = $derived(Object.keys(selected).length);
	let selectableCount = $derived(items.filter(canSelectRow).length);
	let isSelectMode = $derived(selectMode && selectableCount > 0);

	let connectBlocked = $derived(connectionsBlocked(version.current));

	let openedConnectID: string | undefined;

	$effect(() => {
		const connectID = page.url.searchParams.get('connect');
		if (!connectID) {
			openedConnectID = undefined;
			return;
		}

		const match = initialItems.find((item) => item.id === connectID);
		if (!match) {
			openedConnectID = undefined;
			setUrlParamAndUpdateUrl(page.url, 'connect', undefined);
			return;
		}

		const actions = vmcpActions;
		if (!actions || openedConnectID === connectID) return;

		openedConnectID = connectID;
		setUrlParamAndUpdateUrl(page.url, 'connect', undefined);
		untrack(() =>
			actions.openConnect(match, undefined, {
				connectReturn: 'list'
			})
		);
	});

	$effect(() => {
		if (page.url.searchParams.has('inspector')) {
			const id = page.url.searchParams.get('inspector');
			setUrlParamAndUpdateUrl(page.url, 'inspector', undefined);
			const match = initialItems.find((item) => item.id === id);
			if (match) {
				handleTest(match);
			}
		}
	});

	type Item = ReturnType<typeof translateItem>;

	/** Catalog entry id first, matching the id stored by the vMCP settings server filter. */
	function componentFilterId(component: { id?: string; mcpServerCatalogEntryID?: string }) {
		return component.mcpServerCatalogEntryID || component.id || '';
	}

	function serverFilterLabel(id: string) {
		for (const row of filterRows) {
			const source = row.vmcp.components ?? [];
			for (let index = 0; index < source.length; index++) {
				if (componentFilterId(source[index]) !== id) continue;
				return row.componentServers[index]?.name || id;
			}
		}
		return id;
	}

	function translateItem(item: VMCP) {
		const componentServers = components(item);
		return {
			id: item.id,
			componentServers,
			vmcp: item,
			displayName: item.displayName || m.vmcps_untitled_vmcp(),
			description: item.description ?? '',
			owner: getVMcpCreator(item, usersMap, false, true) ?? '',
			ownerId: item.creatorUserID,
			serverNames: componentServers.map((component) => component.name),
			componentIds: (item.components ?? [])
				.map((component) => componentFilterId(component))
				.filter(Boolean),
			status: VMCP_STATUS_FILTER_OPTIONS.filter((option) =>
				vmcpMatchesStatusFilter(item, option.id, vmcpInstances.current.items, profile.current.id)
			).map((option) => option.id)
		};
	}

	function canSelectRow(row: Item) {
		return vmcpItemContext(row.vmcp).canDelete;
	}

	function connectHandler(vmcp: VMCP, options?: VMcpConnectOptions) {
		const connectOptions: VMcpConnectOptions = { connectReturn: 'list', ...options };
		vmcpActions?.openConnect(vmcp, undefined, connectOptions);
	}

	function editInstanceConfiguration(vmcp: VMCP, instance: VMCPInstance) {
		vmcpActions?.openEditInstanceConfiguration(vmcp, instance, { connectReturn: 'list' });
	}

	function connectDisabled(canConnect: boolean) {
		return connectBlocked || !canConnect;
	}

	function connectDisabledMessage(ctx: ReturnType<typeof vmcpItemContext>) {
		if (connectBlocked) return MCP_CONNECTION_INVALID_LICENSE_MESSAGE;
		if (ctx.unavailable) return m.vmcps_unavailable_to_connect();
		if (!ctx.canConnect)
			return ctx.isShared
				? m.vmcps_requires_access_to_connect()
				: m.vmcps_cannot_connect_personal();
		return undefined;
	}

	function handleTest(vmcp: VMCP, toggle?: (open?: boolean) => void) {
		const hasConfiguredInstance = vmcpInstances.current.items.some(
			(candidate) => candidate.vmcpID === vmcp.id && candidate.userID === profile.current.id
		);
		if (hasConfiguredInstance) {
			goto(`/vmcps/${vmcp.id}?view=inspector`);
			toggle?.(false);
			return;
		}
		connectHandler(vmcp, {
			onDismissed: () => setUrlParamAndUpdateUrl(page.url, 'inspector', undefined),
			onConnected: () => {
				setUrlParamAndUpdateUrl(page.url, 'inspector', undefined);
				goto(`/vmcps/${vmcp.id}?view=inspector`);
			},
			connectReturn: 'inspector'
		});
		toggle?.(false);
	}

	function handleSelect(vmcp: VMCP) {
		goto(`/vmcps/${vmcp.id}`);
	}

	function toggleSelected(card: Item) {
		if (selected[card.id]) {
			delete selected[card.id];
			return;
		}
		selected[card.id] = card;
	}

	export function toggleSelectMode() {
		selectMode = !isSelectMode;
	}

	export function hasSelectableItems() {
		return selectableCount > 0;
	}

	export function isInSelectMode() {
		return isSelectMode;
	}

	export function toggleSelectAll() {
		if (selectedCount === selectableCount && selectableCount > 0) {
			selected = {};
			return;
		}
		selected = items.filter(canSelectRow).reduce(
			(acc, item) => {
				acc[item.id] = item;
				return acc;
			},
			{} as Record<string, Item>
		);
	}

	export function isAllSelected() {
		return selectedCount === selectableCount && selectableCount > 0;
	}

	function exitSelecting() {
		selected = {};
		selectMode = false;
	}

	export function resetSelection() {
		exitSelecting();
		tableRef?.clearSelectAll();
	}

	async function handleBulkDelete() {
		if (!pendingBulkDelete?.length) return;
		bulkDeleting = true;
		const deleted = pendingBulkDelete;
		try {
			for (const vmcp of deleted) {
				await UserService.deleteVMCP(vmcp.id);
				onDeleted?.(vmcp);
				delete selected[vmcp.id];
			}
			notifications.add(
				deleted.length === 1
					? m.vmcps_named_deleted({ name: deleted[0].displayName || 'vMCP' })
					: m.vmcps_count_vmcps_deleted({ count: deleted.length }),
				'success'
			);
		} catch {
			notifications.add(m.vmcps_failed_to_delete_vmcps());
		} finally {
			tableRef?.clearSelectAll();
			bulkDeleting = false;
			pendingBulkDelete = undefined;
			selectMode = false;
		}
	}

	function setOverflowHidden(cardId: string, hidden: number) {
		if (overflowHiddenById[cardId] === hidden) return;
		overflowHiddenById[cardId] = hidden;
	}

	function overflowRow(node: HTMLElement, params: { count: number; cardId: string }) {
		let current = params;

		function chips() {
			return [...node.querySelectorAll<HTMLElement>('[data-chip]')];
		}

		function moreEl() {
			return node.querySelector<HTMLElement>('[data-more]');
		}

		function measure() {
			const items = chips();
			const more = moreEl();
			if (items.length === 0) {
				setOverflowHidden(current.cardId, 0);
				return;
			}

			for (const item of items) {
				item.hidden = false;
			}
			if (more) more.hidden = true;

			const available = node.clientWidth;
			const gap = Number.parseFloat(getComputedStyle(node).columnGap) || 8;
			const widths = items.map((item) => item.offsetWidth);

			let used = 0;
			let visible = 0;
			for (let i = 0; i < items.length; i++) {
				const next = used + (i > 0 ? gap : 0) + widths[i];
				if (next <= available + 0.5) {
					used = next;
					visible = i + 1;
				} else {
					break;
				}
			}

			if (visible === items.length) {
				setOverflowHidden(current.cardId, 0);
				return;
			}

			if (more) {
				more.hidden = false;
				more.textContent = m.vmcps_n_more({ count: items.length - Math.max(visible, 1) });
				const moreWidth = more.offsetWidth + gap;
				while (visible > 0 && used + moreWidth > available + 0.5) {
					visible -= 1;
					used -= widths[visible] + (visible > 0 ? gap : 0);
				}
			}

			if (visible < 1) visible = 1;
			for (let i = 0; i < items.length; i++) {
				items[i].hidden = i >= visible;
			}
			if (more) {
				const hidden = items.length - visible;
				more.hidden = hidden <= 0;
				if (hidden > 0) {
					more.textContent = m.vmcps_n_more({ count: hidden });
				}
			}
			setOverflowHidden(current.cardId, Math.max(items.length - visible, 0));
		}

		const observer = new ResizeObserver(measure);
		observer.observe(node);
		requestAnimationFrame(measure);
		return {
			update(next: { count: number; cardId: string }) {
				current = next;
				requestAnimationFrame(measure);
			},
			destroy() {
				observer.disconnect();
			}
		};
	}
</script>

<div class="@container">
	{#if items.length === 0 && (variant !== 'table' || filterRows.length === 0)}
		<div class="flex h-full items-center justify-center">
			{#if noDataContent}
				{@render noDataContent()}
			{:else}
				<p class="text-muted-content text-sm font-light">{m.vmcps_no_vmcps_available_period()}</p>
			{/if}
		</div>
	{:else}
		{#if variant === 'grid'}
			<div class="grid grid-cols-1 items-start gap-4 @2xl:grid-cols-2 @5xl:grid-cols-3">
				{#each items as item (item.id)}
					{@render vmcpCard(item)}
				{/each}
			</div>
		{:else}
			{@render table()}
		{/if}
	{/if}
</div>

{#if variant === 'grid' && isSelectMode}
	{@const deletable = Object.values(selected).filter(canSelectRow)}
	<div class="flex grow"></div>
	<div
		class="border-base-300 bg-base-100 dark:border-base-400 dark:bg-base-300 sticky inset-x-0 bottom-4 z-50 flex items-center gap-4 rounded-full px-4 py-2 shadow-sm"
		role="toolbar"
		aria-label={m.vmcps_selected_vmcp_actions()}
	>
		<p class="text-muted-content pl-4 text-sm font-semibold">
			{m.vmcps_selected_of_total({ selected: selectedCount, total: selectableCount })}
		</p>
		<div class="flex grow items-center justify-end gap-2">
			<button
				class="btn btn-secondary flex items-center gap-1 text-sm font-normal"
				onclick={() => (pendingBulkDelete = deletable.map((row) => row.vmcp))}
				disabled={deletable.length === 0}
			>
				<Trash2 class="size-4" />
				{m.core_delete()}
				{#if deletable.length > 0}
					<span class="pill-primary">{deletable.length}</span>
				{/if}
			</button>
			<button class="btn btn-secondary text-sm font-normal" onclick={exitSelecting}
				>{m.common_cancel()}</button
			>
		</div>
	</div>
{/if}

<VMcpActions bind:this={vmcpActions} fetchVMcpOnAction />

<Confirm
	show={Boolean(pendingBulkDelete?.length)}
	onsuccess={handleBulkDelete}
	oncancel={() => (pendingBulkDelete = undefined)}
	msg=""
	loading={bulkDeleting}
	title={m.vmcps_deployments_confirm_delete()}
>
	{#snippet note()}
		{#if pendingBulkDelete?.length === 1}
			{m.vmcps_delete_confirm_prefix()}<b
				>{pendingBulkDelete[0].displayName ?? m.vmcps_deployments_this_vmcp()}</b
			>{m.vmcps_delete_confirm_suffix()}
		{:else}
			{m.vmcps_bulk_delete_confirm_prefix()}<b
				>{m.vmcps_count_vmcps({ count: pendingBulkDelete?.length ?? 0 })}</b
			>{m.vmcps_bulk_delete_confirm_suffix()}
		{/if}
	{/snippet}
</Confirm>

{#snippet selectionActions(currentSelected: Record<string, Item>)}
	{@const deletable = Object.values(currentSelected).filter(canSelectRow)}
	<div class="flex grow items-center justify-end gap-2 px-4 py-2">
		<button
			class="btn btn-secondary flex items-center gap-1 text-sm font-normal"
			onclick={() => (pendingBulkDelete = deletable.map((row) => row.vmcp))}
			disabled={deletable.length === 0}
		>
			<Trash2 class="size-4" />
			{m.core_delete()}
			{#if deletable.length > 0}
				<span class="pill-primary">{deletable.length}</span>
			{/if}
		</button>
	</div>
{/snippet}

{#snippet table()}
	<div class="dark:bg-base-300 bg-base-100 rounded-md shadow-sm">
		<Table
			bind:this={tableRef}
			data={items}
			filterData={filterRows}
			manualSorting={Boolean(onSort)}
			fields={['displayName', 'owner', 'status', 'serverNames']}
			headers={[
				{ title: m.core_name(), property: 'displayName' },
				{ title: m.vmcps_servers(), property: 'serverNames' },
				{ title: m.core_col_created_by(), property: 'owner' },
				{ title: m.core_status(), property: 'status' }
			]}
			columnMaxWidths={{
				displayName: 300
			}}
			noDataMessage={m.vmcps_no_vmcps_available_period()}
			noAutoHideFields={['displayName']}
			tableSelectActions={selectableCount > 0 ? selectionActions : undefined}
			validateSelect={profile.current.isAdmin?.() ? undefined : canSelectRow}
			disabledSelectMessage={m.vmcps_only_delete_own()}
			remeasureKey={JSON.stringify(overflowHiddenById)}
			setRowClasses={() => 'group'}
			onClickRow={(row) => handleSelect(row.vmcp)}
			classes={{
				root: 'rounded-none rounded-b-md shadow-none'
			}}
			filterable={['status', 'serverNames', 'owner']}
			filterValue={(property, row) => {
				if (property === 'serverNames') return row.componentIds;
				if (property === 'owner') return row.ownerId;
				return undefined;
			}}
			displayValue={(property, value) =>
				property === 'serverNames'
					? serverFilterLabel(String(value ?? ''))
					: property === 'owner'
						? getUserDisplayName(usersMap, String(value ?? ''))
						: property === 'status'
							? (VMCP_STATUS_FILTER_OPTIONS.find((option) => option.id === value)?.label ??
								String(value ?? ''))
							: String(value ?? '')}
			sortable={['displayName', 'serverNames']}
			sortValue={(property, row) =>
				property === 'serverNames' ? (row.vmcp.components?.length ?? 0) : undefined}
			initSort={initSort && {
				...initSort,
				property:
					initSort.property === 'name'
						? 'displayName'
						: initSort.property === 'componentServers'
							? 'serverNames'
							: initSort.property
			}}
			filters={filters
				? Object.fromEntries(
						[
							['serverNames', parseSelectedFilterIds(filters.componentFilterBy)],
							['owner', parseSelectedFilterIds(filters.creatorFilterBy)],
							['status', parseSelectedFilterIds(filters.statusFilterBy)]
						].filter(([, values]) => values.length > 0)
					)
				: undefined}
			onSort={(property, direction) => {
				let urlPropertyParam: VMcpSortBy | undefined;
				switch (property) {
					case 'displayName':
						urlPropertyParam = 'name';
						break;
					case 'serverNames':
						urlPropertyParam = 'componentServers';
						break;
					default:
						urlPropertyParam = undefined;
						break;
				}

				if (urlPropertyParam) {
					if (onSort) onSort(urlPropertyParam, direction);
					else setSortUrlParams(urlPropertyParam, direction);
				}
			}}
			onFilter={(property, values) => {
				if (onFilterChange) {
					if (property === 'serverNames') onFilterChange('componentFilterBy', values);
					else if (property === 'owner') onFilterChange('creatorFilterBy', values);
					else if (property === 'status') onFilterChange('statusFilterBy', values);
					return;
				}
				if (property === 'serverNames') {
					setUrlParamAndUpdateUrl(page.url, 'components', values.join(','));
				} else if (property === 'owner') {
					setUrlParamAndUpdateUrl(page.url, 'creator', values.join(','));
				} else {
					setUrlParamAndUpdateUrl(page.url, property, values.join(','));
				}
			}}
			onClearAllFilters={() => {
				if (onFilterChange) {
					onFilterChange('statusFilterBy', []);
					onFilterChange('componentFilterBy', []);
					onFilterChange('creatorFilterBy', []);
					return;
				}
				clearUrlParams(['creator', 'status', 'components']);
			}}
		>
			{#snippet onRenderColumn(property, row)}
				{#if property === 'displayName'}
					<div class="flex min-w-0 items-center gap-2">
						<VMcpIcon class="size-8" components={row.componentServers} />
						<div class="min-w-0">
							<div class="flex min-w-0 items-center gap-2">
								<p class="truncate" title={row.displayName}>{row.displayName}</p>
								<!-- svelte-ignore a11y_no_static_element_interactions -->
								<span
									class="shrink-0"
									onclick={(e) => e.stopPropagation()}
									onkeydown={(e) => e.stopPropagation()}
								>
									<VMcpCatalogSyncedIndicator vmcp={row.vmcp} />
								</span>
							</div>
							<p class="text-muted-content line-clamp-1 text-xs" title={row.description}>
								{stripMarkdownToText(row.description) || '—'}
							</p>
						</div>
					</div>
				{:else if property === 'serverNames'}
					{@const serverNames = getDisplayListText(row.serverNames, 3)}
					{#if serverNames}
						<p class="line-clamp-1" title={serverNames}>
							{serverNames}
						</p>
					{:else}
						<p class="line-clamp-1" title="—">—</p>
					{/if}
				{:else if property === 'status'}
					<VMcpStatusBadge
						vmcp={row.vmcp}
						showEmpty
						onUpdated={onUpdate}
						openSelectInstance={vmcpActions?.openSelectInstance}
						openUpdateConfirm={vmcpActions?.openUpdateConfirm}
						openEditInstanceConfiguration={editInstanceConfiguration}
					/>
				{:else}
					{row[property as keyof typeof row]}
				{/if}
			{/snippet}

			{#snippet actions(row)}
				{@const ctx = vmcpItemContext(row.vmcp)}
				<div class="flex items-center gap-2">
					{#if !responsive.isMobile}
						<div use:tooltip={{ text: connectDisabledMessage(ctx) }}>
							<button
								class="btn rounded-md border border-base-300 dark:border-base-400 bg-primary/10 font-mono text-[10px] uppercase not-disabled:hover:bg-primary not-disabled:hover:text-primary-content"
								onclick={(e) => {
									e.stopPropagation();
									connectHandler(row.vmcp);
								}}
								disabled={connectDisabled(ctx.canConnect)}
								aria-disabled={connectDisabled(ctx.canConnect)}
							>
								{m.vmcps_connect()}
							</button>
						</div>
						<IconButton
							tooltip={{ text: m.vmcps_test_vmcp() }}
							onclick={(e) => {
								e.stopPropagation();
								handleTest(row.vmcp);
							}}
							disabled={connectDisabled(ctx.canConnect)}
							aria-disabled={connectDisabled(ctx.canConnect)}
						>
							<MessageCircle class="size-4" />
						</IconButton>
					{/if}
					{#if ctx.hasActions || (responsive.isMobile && ctx.canConnect)}
						<DotDotDot
							class="hover:dark:bg-base-100/50"
							classes={{ menu: 'min-w-48' }}
							ariaLabel={m.vmcps_deployments_actions_for_named({ name: ctx.name })}
						>
							{#snippet icon()}
								<Ellipsis class="size-4" />
							{/snippet}

							{#snippet children({ toggle, open })}
								{#if responsive.isMobile}
									<button
										class="menu-button"
										disabled={connectDisabled(ctx.canConnect)}
										use:tooltip={{ text: connectDisabledMessage(ctx) }}
										onclick={(e) => {
											e.stopPropagation();
											connectHandler(row.vmcp);
											toggle(false);
										}}
									>
										<Plug class="size-4" />
										{m.vmcps_connect()}
									</button>
									<button
										class="menu-button"
										disabled={connectDisabled(ctx.canConnect)}
										use:tooltip={{ text: connectDisabledMessage(ctx) }}
										onclick={(e) => {
											e.stopPropagation();
											handleTest(row.vmcp, toggle);
										}}
									>
										<MessageCircle class="size-4" />
										{m.vmcps_test_vmcp()}
									</button>
								{/if}
								{#if ctx.hasActions}
									<VMcpMenuActions
										vmcp={row.vmcp}
										{toggle}
										menuOpen={open}
										openReauthenticate={vmcpActions?.openReauthenticate}
										onDelete={() => onDelete?.(row.vmcp)}
										onUpdated={onUpdate}
										openSelectInstance={vmcpActions?.openSelectInstance}
										openDiff={vmcpActions?.openDiff}
										openUpdateConfirm={vmcpActions?.openUpdateConfirm}
										openEditInstanceConfiguration={editInstanceConfiguration}
									/>
								{/if}
							{/snippet}
						</DotDotDot>
					{:else}
						<div class="size-10"></div>
					{/if}
				</div>
			{/snippet}
		</Table>
	</div>
{/snippet}

{#snippet vmcpCard(card: Item)}
	<VMcpCard
		vmcp={card.vmcp}
		selectAriaLabel={isSelectMode
			? m.vmcps_select_named({ name: card.displayName })
			: m.vmcps_open_named({ name: card.displayName || m.vmcps_untitled_vmcp() })}
		selected={Boolean(selected[card.id])}
		selecting={isSelectMode}
		onSelect={() => {
			if (!isSelectMode) {
				handleSelect(card.vmcp);
				return;
			}
			if (!canSelectRow(card)) return;
			toggleSelected(card);
		}}
		onConnect={(options) => connectHandler(card.vmcp, options)}
		openReauthenticate={vmcpActions?.openReauthenticate}
		onDelete={() => onDelete?.(card.vmcp)}
		{onUpdate}
		openSelectInstance={vmcpActions?.openSelectInstance}
		openDiff={vmcpActions?.openDiff}
		openUpdateConfirm={vmcpActions?.openUpdateConfirm}
		openEditInstanceConfiguration={editInstanceConfiguration}
		class="h-full text-base-content border-base-300 dark:border-base-400 bg-base-100 dark:bg-base-300 group @container cursor-pointer gap-3 rounded-lg border p-3 shadow-xs transition-[transform,box-shadow,border-color] duration-150 hover:border-primary dark:hover:border-primary hover:shadow-md"
		owner={getVMcpCreator(card.vmcp, usersMap)}
	>
		{#snippet icon()}
			<VMcpIcon components={card.componentServers} />
		{/snippet}
		{@render serversPanel(card)}
	</VMcpCard>
{/snippet}

{#snippet serverChip(component: VMcpComponentView, asRowChip = false)}
	<div
		data-chip={asRowChip ? true : undefined}
		data-name={asRowChip ? component.name : undefined}
		class="bg-base-100 dark:bg-base-300 border-base-300 dark:border-base-400 group-hover:border-primary/40 flex shrink-0 items-center gap-2 rounded-md border pr-2 transition-colors"
	>
		<McpServerIcon
			icon={component.icon}
			width={12}
			height={12}
			class="size-3"
			classes={{ root: 'rounded-r-none' }}
		/>
		<span class="text-xs whitespace-nowrap">{component.name}</span>
	</div>
{/snippet}

{#snippet serversPanel(card: Item)}
	{@const hiddenCount = overflowHiddenById[card.id] ?? 0}
	{@const overflowed = hiddenCount > 0 ? card.componentServers.slice(-hiddenCount) : []}
	{#if card.componentServers.length === 0}
		{#if variant === 'table'}
			<span class="text-muted-content text-xs italic">{m.vmcps_no_servers()}</span>
		{:else}
			<p class="text-muted-content py-2 text-center text-xs italic">
				{m.vmcps_no_servers_yet_open_designer()}
			</p>
		{/if}
	{:else}
		<div
			class="flex flex-nowrap items-center gap-2 overflow-hidden"
			use:overflowRow={{ count: card.componentServers.length, cardId: card.id }}
		>
			{#each card.componentServers as component (component.key)}
				{@render serverChip(component, true)}
			{/each}
			{#snippet moreContent()}
				<div class="flex max-w-xs flex-wrap gap-1 text-left font-normal">
					{#each overflowed as component (component.key)}
						{@render serverChip(component)}
					{/each}
				</div>
			{/snippet}
			{#key hiddenCount}
				<div
					data-more
					hidden={hiddenCount <= 0}
					aria-label={hiddenCount > 0 ? m.vmcps_n_more_servers({ count: hiddenCount }) : undefined}
					class="pointer-events-auto relative z-10 border-base-400 text-muted-content flex shrink-0 items-center justify-center rounded-md border border-dashed px-1.5 py-1 font-mono text-xs whitespace-nowrap"
					use:tooltip={hiddenCount > 0
						? {
								snippet: moreContent,
								placement: 'top',
								classes: ['tooltip-surface', 'w-fit']
							}
						: undefined}
				></div>
			{/key}
		</div>
	{/if}
{/snippet}
