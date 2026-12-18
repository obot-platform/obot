<script lang="ts">
	import { page } from '$app/state';
	import Layout from '$lib/components/Layout.svelte';
	import McpServerEntryForm from '$lib/components/admin/McpServerEntryForm.svelte';
	import McpDetachedNotice from '$lib/components/mcp/McpDetachedNotice.svelte';
	import { VirtualPageViewport } from '$lib/components/ui/virtual-page';
	import { DEFAULT_MCP_CATALOG_ID, PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { m } from '$lib/i18n';
	import { AdminService } from '$lib/services';
	import { getMCPDisplayName } from '$lib/services/user/mcp.js';
	import { profile } from '$lib/stores';
	import { isConnectorsNavigation } from '../../../../utils.js';
	import { type Component } from 'svelte';
	import { fly } from 'svelte/transition';

	const duration = PAGE_TRANSITION_DURATION;

	let { data } = $props();
	let { catalogEntry, mcpServer } = $derived(data);

	let sourceEntity = $derived(
		catalogEntry?.powerUserWorkspaceID ? ('workspace' as const) : ('catalog' as const)
	);
	let sourceID = $derived(catalogEntry?.powerUserWorkspaceID || DEFAULT_MCP_CATALOG_ID);

	let isAdminReadonly = $derived(profile.current.isAdminReadonly?.());
	let isSourcedEntry = $derived(
		catalogEntry && 'sourceURL' in catalogEntry && !!catalogEntry.sourceURL
	);
	let preview = $derived(isConnectorsNavigation(page.url));

	async function acceptOwnership() {
		if (!catalogEntry) return;
		catalogEntry = await AdminService.acceptMCPCatalogEntryOwnership(
			DEFAULT_MCP_CATALOG_ID,
			catalogEntry.id
		);
	}

	let title = $derived(
		getMCPDisplayName(mcpServer) || getMCPDisplayName(catalogEntry) || m.mcps_server_fallback_name()
	);
</script>

<Layout
	main={{
		component: VirtualPageViewport as unknown as Component,
		props: { class: '', as: 'main', itemHeight: 56, overscan: 5, disabled: true }
	}}
	{title}
	showBackButton
>
	<div class="flex h-full flex-col gap-6" in:fly={{ x: 100, delay: duration, duration }}>
		{#if profile.current.hasAdminAccess?.()}
			<McpDetachedNotice
				detached={catalogEntry?.detached}
				sourceURL={catalogEntry?.sourceURL}
				variant="notification"
				onAcceptOwnership={isAdminReadonly ? undefined : acceptOwnership}
				tunnelRequired={catalogEntry?.manifest.remoteConfig?.tunnelRequired}
			/>
		{/if}

		<McpServerEntryForm
			entry={catalogEntry}
			server={mcpServer}
			type={catalogEntry?.manifest.runtime === 'remote' ? 'remote' : 'hosted'}
			readonly={isAdminReadonly || isSourcedEntry}
			id={sourceID}
			entity={sourceEntity}
			limitViews={preview ? ['overview', 'tools'] : undefined}
		/>
	</div>
</Layout>

<svelte:head>
	<title>Obot | {catalogEntry?.manifest?.name ?? m.mcps_server_fallback_name()}</title>
</svelte:head>
