<script lang="ts">
	import { page } from '$app/state';
	import CopyButton from '$lib/components/CopyButton.svelte';
	import Layout from '$lib/components/Layout.svelte';
	import McpServerEntryForm from '$lib/components/admin/McpServerEntryForm.svelte';
	import McpDeprecatedNotice from '$lib/components/mcp/McpDeprecatedNotice.svelte';
	import McpDetachedNotice from '$lib/components/mcp/McpDetachedNotice.svelte';
	import McpServerActions from '$lib/components/mcp/McpServerActions.svelte';
	import { VirtualPageViewport } from '$lib/components/ui/virtual-page';
	import { DEFAULT_MCP_CATALOG_ID, PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { m } from '$lib/i18n';
	import { AdminService } from '$lib/services';
	import { isDeprecatedMCPServer, isMultiUserCatalogEntry } from '$lib/services/user/mcp';
	import { profile, notifications } from '$lib/stores';
	import { isConnectorsNavigation } from '../../utils';
	import { untrack, type Component } from 'svelte';
	import { fly } from 'svelte/transition';

	const duration = PAGE_TRANSITION_DURATION;

	let { data } = $props();
	let catalogEntry = $state(untrack(() => data.catalogEntry));

	let isAdminReadonly = $derived(profile.current.isAdminReadonly?.());
	let isSourcedEntry = $derived(
		catalogEntry && 'sourceURL' in catalogEntry && !!catalogEntry.sourceURL
	);
	let deprecated = $derived(isDeprecatedMCPServer(catalogEntry));

	let workspaceId = $derived(catalogEntry?.powerUserWorkspaceID);
	let serverScopeEntity = $derived(workspaceId ? ('workspace' as const) : ('catalog' as const));
	let serverScopeID = $derived(workspaceId || DEFAULT_MCP_CATALOG_ID);
	let preview = $derived(isConnectorsNavigation(page.url));
	// GitOps vMCPs can reference catalog entries by ID, except workspace and detached entries.
	let gitOpsReference = $derived(
		profile.current.hasAdminAccess?.() && catalogEntry && !workspaceId && !catalogEntry.detached
			? `obot::${catalogEntry.id}`
			: undefined
	);

	async function acceptOwnership() {
		if (!catalogEntry) return;
		catalogEntry = await AdminService.acceptMCPCatalogEntryOwnership(
			DEFAULT_MCP_CATALOG_ID,
			catalogEntry.id
		);
	}

	let title = $derived(catalogEntry?.manifest?.name ?? m.mcps_server_fallback_name());
	let promptInitialLaunch = $derived(page.url.searchParams.get('launch') === 'true');
	let promptOAuthConfig = $derived(page.url.searchParams.get('configure-oauth') === 'true');
</script>

<Layout
	main={{
		component: VirtualPageViewport as unknown as Component,
		props: { class: '', as: 'main', itemHeight: 56, overscan: 5, disabled: true }
	}}
	{title}
	showBackButton
>
	{#snippet rightNavActions()}
		<McpServerActions
			entry={catalogEntry}
			catalogID={workspaceId ? undefined : serverScopeID}
			workspaceID={workspaceId}
			{promptInitialLaunch}
			{promptOAuthConfig}
			onOAuthConfigured={() => {
				if (!catalogEntry) return;
				AdminService.getMCPCatalogEntry(DEFAULT_MCP_CATALOG_ID, catalogEntry.id).then((entry) => {
					catalogEntry = entry;
				});
			}}
			onConnect={({ entry, server }) => {
				if (isMultiUserCatalogEntry(entry) && server) {
					notifications.add(
						m.mcps_server_created({ name: String(server.alias || server.manifest.name) }),
						'success'
					);
				}
			}}
			hideActions
		/>
	{/snippet}
	<div class="flex h-full flex-col gap-6" in:fly={{ x: 100, delay: duration, duration }}>
		<McpDeprecatedNotice {deprecated} variant="notification" />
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
			type={catalogEntry?.manifest.runtime === 'remote' ? 'remote' : 'hosted'}
			readonly={isAdminReadonly || isSourcedEntry}
			canPopulateToolPreview={!isAdminReadonly &&
				(!isSourcedEntry || !!profile.current.hasAdminAccess?.())}
			id={serverScopeID}
			entity={serverScopeEntity}
			limitViews={preview ? ['overview', 'tools'] : undefined}
		>
			{#snippet titleActions()}
				<CopyButton
					text={gitOpsReference}
					tooltipText={m.mcps_copy_gitops_reference_tooltip()}
					tooltipPlacement="bottom"
					noButtonText
					classes={{ button: 'btn btn-square btn-ghost btn-sm text-muted-content' }}
				/>
			{/snippet}
		</McpServerEntryForm>
	</div>
</Layout>

<svelte:head>
	<title>Obot | {catalogEntry?.manifest?.name ?? m.mcps_server_fallback_name()}</title>
</svelte:head>
