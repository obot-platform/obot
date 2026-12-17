<script lang="ts">
	import { m } from '$lib/i18n';
	import {
		editVMcpInstanceConfiguration,
		updateVMcp,
		vmcpIsUpdating,
		vmcpItemContext,
		type OpenEditInstanceConfiguration,
		type OpenSelectInstance,
		type OpenUpdateConfirm
	} from '$lib/runes/vmcps/vmcpItem.svelte';
	import type { VMCP } from '$lib/services';
	import { vmcpTunnelAssignmentErrors } from '$lib/services/vmcps/utils';
	import { onDestroy } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		vmcp: VMCP;
		showEmpty?: boolean;
		class?: string;
		onUpdated?: (vmcp: VMCP) => void;
		openSelectInstance?: OpenSelectInstance;
		openUpdateConfirm?: OpenUpdateConfirm;
		openEditInstanceConfiguration?: OpenEditInstanceConfiguration;
	}

	let {
		vmcp,
		showEmpty = false,
		class: clazz,
		onUpdated,
		openSelectInstance,
		openUpdateConfirm,
		openEditInstanceConfiguration
	}: Props = $props();

	let destroyed = false;
	let ctx = $derived(vmcpItemContext(vmcp));
	let updating = $derived(vmcpIsUpdating(vmcp.id));
	let canEditInstanceConfiguration = $derived(
		Boolean(openEditInstanceConfiguration) && ctx.canEditInstanceConfiguration
	);
	// A component whose tunnel assignment cannot be adopted keeps serving its snapshot, so nothing else shows why it
	// is not updated.
	let tunnelAssignmentErrors = $derived(vmcpTunnelAssignmentErrors(vmcp));
	let badgeClass = $derived(twMerge('badge badge-xs shrink-0 gap-1 badge-soft text-nowrap', clazz));

	onDestroy(() => {
		destroyed = true;
	});
</script>

{#if tunnelAssignmentErrors.length > 0}
	<div
		class={twMerge(badgeClass, 'badge-warning')}
		role="status"
		title={tunnelAssignmentErrors.map(({ name, error }) => `${name}: ${error}`).join('\n')}
	>
		<span class="status status-warning" aria-hidden="true"></span>
		<span>{m.vmcps_tunnel_assignment_blocked()}</span>
	</div>
{/if}
{#if ctx.needsAdminConfiguration}
	<div class={twMerge(badgeClass, 'badge-warning')} role="status">
		<span class="status status-warning" aria-hidden="true"></span>
		<span>{m.core_mcp_value_configuration_required()}</span>
	</div>
{:else if openUpdateConfirm && ctx.missingCatalogEntry && ctx.canUpdate}
	<button
		class={twMerge(badgeClass, 'badge-warning')}
		onclick={(e) => {
			e.stopPropagation();
			// The update dialog explains catalog ownership and the recorded reasons. It re-reads the
			// vMCP, so if sync restored the entry it can offer the real update instead.
			openUpdateConfirm(vmcp, () => updateVMcp(vmcp, onUpdated, () => destroyed));
		}}
	>
		<span class="status status-warning"></span>
		{m.vmcps_catalog_entry_missing()}
	</button>
{:else if openUpdateConfirm && ctx.needsUpdate && ctx.canUpdate}
	<button
		class={twMerge(badgeClass, 'badge-primary')}
		disabled={updating}
		onclick={(e) => {
			e.stopPropagation();
			openUpdateConfirm(vmcp, () => updateVMcp(vmcp, onUpdated, () => destroyed));
		}}
	>
		<span class="status status-primary"></span>
		{m.vmcps_update_available()}
	</button>
{:else if ctx.unavailable}
	<div class={twMerge(badgeClass, 'badge-error')} role="status">
		<span class="status status-error" aria-hidden="true"></span>
		<span>{m.vmcps_unavailable()}</span>
	</div>
{:else if ctx.instancesNeedingConfiguration.length > 0 && canEditInstanceConfiguration}
	<button
		class={twMerge(badgeClass, 'badge-warning')}
		onclick={(e) => {
			e.stopPropagation();
			editVMcpInstanceConfiguration(vmcp, openSelectInstance, openEditInstanceConfiguration);
		}}
	>
		<span class="status status-warning"></span>
		{m.core_mcp_value_not_configured()}
	</button>
{:else if ctx.connected}
	<div class={twMerge(badgeClass, 'badge-primary')} role="status">
		<span class="status status-primary" aria-hidden="true"></span>
		<span>{m.core_mcp_value_connected()}</span>
	</div>
{:else if showEmpty}
	<span class="text-muted-content text-xs">—</span>
{/if}
