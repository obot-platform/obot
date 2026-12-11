<script lang="ts">
	import { HttpError } from '$lib/errors';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import {
		AdminService,
		type MCPCatalogEntry,
		type MCPCatalogEntryTunnelAssignment,
		type MCPTunnel
	} from '$lib/services';
	import { notifications, profile } from '$lib/stores';
	import Select from '../Select.svelte';
	import { CircleCheck, Info, TriangleAlert } from '@lucide/svelte';

	interface Props {
		entry: MCPCatalogEntry;
		catalogId: string;
	}

	let { entry, catalogId }: Props = $props();

	const sourceURL = $derived(entry.sourceURL ?? '');
	const entryKey = $derived(entry.manifest.entryKey ?? '');
	const fixedURL = $derived(entry.manifest.remoteConfig?.fixedURL ?? '');
	const tunnelRequired = $derived(entry.manifest.remoteConfig?.tunnelRequired === true);
	const canRead = $derived(Boolean(profile.current.hasAdminAccess?.()));
	const canEdit = $derived(
		Boolean(profile.current.isAdmin?.()) && !profile.current.isAdminReadonly?.()
	);

	let assignment = $state<MCPCatalogEntryTunnelAssignment | null>();
	let tunnels = $state<MCPTunnel[]>([]);
	let loading = $state(false);
	let loadError = $state<string>();
	let saving = $state(false);
	let clearing = $state(false);
	let actionError = $state<string>();
	let selectedTunnel = $state('');
	let expectedURL = $state('');

	let loadedKey = '';
	let loadID = 0;

	const tunnelOptions = $derived(
		tunnels.map((tunnel) => ({
			id: tunnel.id,
			label: tunnel.manifest.displayName?.trim() || tunnel.id
		}))
	);
	const assignedTunnelLabel = $derived(
		assignment
			? (tunnelOptions.find((option) => option.id === assignment?.tunnelName)?.label ??
					assignment.tunnelName)
			: ''
	);
	const needsApproval = $derived(assignment?.valid === false);

	$effect(() => {
		const key = `${catalogId}\u0000${entryKey}\u0000${sourceURL}`;
		if (!canRead || !catalogId || !entryKey || !sourceURL || key === loadedKey) return;
		loadedKey = key;
		void load();
	});

	function syncForm() {
		selectedTunnel = assignment?.tunnelName || tunnelOptions[0]?.id || '';
		expectedURL = assignment?.currentURL || fixedURL;
	}

	async function load() {
		const id = ++loadID;
		loading = true;
		loadError = undefined;
		try {
			const response = await AdminService.getMCPCatalogEntryTunnelAssignment(
				catalogId,
				entryKey,
				sourceURL,
				{ dontLogErrors: true }
			);
			if (id === loadID) {
				assignment = response;
			}
		} catch (error) {
			if (id !== loadID) return;
			if (error instanceof HttpError && error.statusCode === 404) {
				assignment = null;
			} else {
				loadError = error instanceof Error ? error.message : m.mcps_unknown_error();
				assignment = undefined;
			}
		} finally {
			if (id === loadID) {
				loading = false;
				syncForm();
			}
		}

		try {
			const loadedTunnels = await AdminService.listMCPTunnels({ dontLogErrors: true });
			if (id !== loadID) return;
			tunnels = loadedTunnels;
			if (!selectedTunnel) {
				selectedTunnel = assignment?.tunnelName || tunnelOptions[0]?.id || '';
			}
		} catch {
			if (id === loadID) tunnels = [];
		}
	}

	async function saveAssignment() {
		if (!selectedTunnel || !expectedURL.trim()) return;
		saving = true;
		actionError = undefined;
		try {
			assignment = await AdminService.setMCPCatalogEntryTunnelAssignment(
				catalogId,
				entryKey,
				sourceURL,
				{ tunnelName: selectedTunnel, expectedURL: expectedURL.trim() },
				{ dontLogErrors: true }
			);
			notifications.add(m.mcps_catalog_tunnel_assignment_updated(), 'success');
			syncForm();
		} catch (error) {
			actionError = error instanceof Error ? error.message : m.mcps_unknown_error();
		} finally {
			saving = false;
		}
	}

	async function approveURL() {
		if (!assignment) return;
		saving = true;
		actionError = undefined;
		try {
			assignment = await AdminService.setMCPCatalogEntryTunnelAssignment(
				catalogId,
				entryKey,
				sourceURL,
				{ tunnelName: assignment.tunnelName, expectedURL: assignment.currentURL },
				{ dontLogErrors: true }
			);
			notifications.add(m.mcps_catalog_tunnel_assignment_updated(), 'success');
			syncForm();
		} catch (error) {
			actionError = error instanceof Error ? error.message : m.mcps_unknown_error();
		} finally {
			saving = false;
		}
	}

	async function clearAssignment() {
		clearing = true;
		actionError = undefined;
		try {
			await AdminService.clearMCPCatalogEntryTunnelAssignment(catalogId, entryKey, sourceURL, {
				dontLogErrors: true
			});
			assignment = null;
			notifications.add(m.mcps_catalog_tunnel_assignment_cleared(), 'success');
			syncForm();
		} catch (error) {
			actionError = error instanceof Error ? error.message : m.mcps_unknown_error();
		} finally {
			clearing = false;
		}
	}
</script>

{#if canRead && sourceURL && entryKey && entry.manifest.runtime === 'remote'}
	<section
		class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-4 rounded-lg border border-transparent p-4 shadow-sm"
	>
		<div class="flex flex-wrap items-start justify-between gap-3">
			<div class="flex flex-col gap-1">
				<h2 class="text-sm font-semibold">{m.mcps_catalog_tunnel_assignment_title()}</h2>
				<p class="text-muted-content text-xs font-light">
					{m.mcps_catalog_tunnel_assignment_description()}
				</p>
			</div>
			{#if tunnelRequired}
				<span class="badge badge-soft badge-warning badge-sm gap-1">
					<TriangleAlert class="size-3" />
					{m.mcps_catalog_tunnel_assignment_required()}
				</span>
			{/if}
		</div>

		{#if loading && assignment === undefined}
			<div class="text-muted-content flex items-center gap-2 text-sm font-light" role="status">
				<Loading class="size-4" />
				{m.mcps_catalog_tunnel_assignment_loading()}
			</div>
		{:else if loadError}
			<div class="notification-alert p-3 text-sm font-light" role="alert">
				<div class="flex items-start gap-3">
					<TriangleAlert class="mt-0.5 size-5 shrink-0" />
					<div>
						<p class="font-semibold">{m.mcps_catalog_tunnel_assignment_load_failed()}</p>
						<p>{loadError}</p>
					</div>
				</div>
			</div>
		{:else if assignment}
			<div class="flex flex-col gap-3">
				<div class="flex flex-wrap items-center gap-2">
					<span class="text-muted-content text-xs font-light">
						{m.mcps_catalog_tunnel_assignment_assigned()}
					</span>
					<span class="pill-rounded">{assignedTunnelLabel}</span>
					{#if assignment.valid}
						<span class="badge badge-soft badge-success badge-sm gap-1">
							<CircleCheck class="size-3" />
							{m.mcps_catalog_tunnel_assignment_valid()}
						</span>
					{/if}
				</div>

				{#if needsApproval}
					<div class="notification-alert p-3 text-sm font-light" role="alert">
						<div class="flex items-start gap-3">
							<TriangleAlert class="mt-0.5 size-5 shrink-0" />
							<div class="flex flex-col gap-2">
								<p>{m.mcps_catalog_tunnel_assignment_invalid()}</p>
								{#if assignment.reason}
									<p class="text-xs">{assignment.reason}</p>
								{/if}
								<dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs">
									<dt class="font-medium">
										{m.mcps_catalog_tunnel_assignment_expected_url_value()}
									</dt>
									<dd class="break-all">{assignment.expectedURL}</dd>
									<dt class="font-medium">{m.mcps_catalog_tunnel_assignment_current_url()}</dt>
									<dd class="break-all">{assignment.currentURL}</dd>
								</dl>
								{#if canEdit}
									<button
										type="button"
										class="btn btn-secondary btn-sm self-start"
										disabled={saving}
										onclick={approveURL}
									>
										{m.mcps_catalog_tunnel_assignment_approve()}
									</button>
								{/if}
							</div>
						</div>
					</div>
				{/if}
			</div>
		{:else if assignment === null}
			{#if tunnelRequired}
				<div class="notification-alert p-3 text-sm font-light" role="alert">
					<div class="flex items-start gap-3">
						<TriangleAlert class="mt-0.5 size-5 shrink-0" />
						<p>{m.mcps_catalog_tunnel_assignment_unassigned_warning()}</p>
					</div>
				</div>
			{:else}
				<div class="notification-info flex items-center gap-2 p-3 text-sm font-light">
					<Info class="size-5 shrink-0" />
					<p>{m.mcps_catalog_tunnel_assignment_not_assigned()}</p>
				</div>
			{/if}
		{/if}

		{#if canEdit && !loading && !loadError && assignment !== undefined}
			<div class="flex flex-col gap-2 border-t border-base-300 pt-4">
				<label for="catalog-entry-tunnel" class="text-sm font-light">
					{m.mcps_catalog_remote_remote_tunnel()}
				</label>
				<Select
					id="catalog-entry-tunnel"
					options={tunnelOptions}
					selected={selectedTunnel}
					placeholder={m.mcps_catalog_tunnel_assignment_select_tunnel()}
					disabled={tunnelOptions.length === 0 || saving || clearing}
					searchInDropdown={tunnelOptions.length > 8}
					onSelect={(option) => {
						selectedTunnel = String(option.id);
					}}
				/>
				{#if tunnelOptions.length === 0}
					<p class="text-muted-content text-xs font-light">
						{m.mcps_catalog_remote_remote_no_tunnels()}
					</p>
				{/if}

				<label for="catalog-entry-tunnel-expected-url" class="text-sm font-light">
					{m.mcps_catalog_tunnel_assignment_expected_url()}
				</label>
				<input
					id="catalog-entry-tunnel-expected-url"
					class="input"
					bind:value={expectedURL}
					disabled={saving || clearing}
				/>
				<p class="text-muted-content text-xs font-light">
					{m.mcps_catalog_tunnel_assignment_expected_url_hint()}
				</p>

				{#if actionError}
					<p class="text-sm font-medium text-error" role="alert">{actionError}</p>
				{/if}

				<div class="flex flex-wrap items-center gap-2">
					<button
						type="button"
						class="btn btn-primary btn-sm"
						disabled={!selectedTunnel || !expectedURL.trim() || saving || clearing}
						onclick={saveAssignment}
					>
						{assignment
							? m.mcps_catalog_tunnel_assignment_update()
							: m.mcps_catalog_tunnel_assignment_assign()}
					</button>
					{#if assignment}
						<button
							type="button"
							class="btn btn-secondary btn-sm"
							disabled={saving || clearing}
							onclick={clearAssignment}
						>
							{m.mcps_catalog_tunnel_assignment_clear()}
						</button>
					{/if}
					{#if saving || clearing}
						<Loading class="size-4" />
					{/if}
				</div>
			</div>
		{/if}
	</section>
{/if}
