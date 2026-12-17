<script lang="ts">
	import { isAbortError } from '$lib/errors';
	import { m } from '$lib/i18n';
	import type { EntryDrag } from '$lib/runes/vmcps/entryDrag.svelte';
	import { vmcpItemContext } from '$lib/runes/vmcps/vmcpItem.svelte';
	import { UserService, type OrgUser, type VMCP, type VMCPInstance } from '$lib/services';
	import { windowRange } from '$lib/services/vmcps/camera';
	import {
		VMCP_COMPONENT_HEIGHT,
		VMCP_COMPONENT_WINDOW_THRESHOLD
	} from '$lib/services/vmcps/constants';
	import type {
		RowContext,
		VMcpComponentView,
		VMcpConnectOptions
	} from '$lib/services/vmcps/types';
	import { getToolCounts, getVMcpCreator } from '$lib/services/vmcps/utils';
	import { profile } from '$lib/stores';
	import { hasAccessWithinSubjects } from '$lib/subjectResolver';
	import DotDotDot from '../DotDotDot.svelte';
	import InfoTooltip from '../InfoTooltip.svelte';
	import McpServerIcon from './McpServerIcon.svelte';
	import VMcpCard from './VMcpCard.svelte';
	import VMcpIcon from './VMcpIcon.svelte';
	import './vmcpGraph.css';
	import { KeyRound, Layers } from '@lucide/svelte';
	import { fade } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	const CREATE_WIRE_DURATION_MS = 250;
	const CHAIN_STAGGER_MS = 120;
	const CHAIN_STAGGER_MAX_STEPS = 6;

	interface Props {
		vmcp: VMCP;
		components: VMcpComponentView[];
		context: RowContext;
		drag: EntryDrag;
		onEdit?: () => void;
		onConnect: (options?: VMcpConnectOptions) => void;
		onDelete?: () => void;
		onUpdate?: (vmcp: VMCP) => void;
		onSelectComponent?: (component: VMcpComponentView) => void;
		onReauthenticateComponent?: (componentID: string) => Promise<void>;
		usersMap: Map<string, OrgUser>;
		openSelectInstance?: (
			instances: VMCPInstance[],
			onSelect: (instance: VMCPInstance) => void,
			title?: string
		) => void;
		openDiff?: (vmcp: VMCP) => void;
		openUpdateConfirm?: (vmcp: VMCP, onConfirm: () => Promise<void>) => void;
		openEditInstanceConfiguration?: (vmcp: VMCP, instance: VMCPInstance) => void;
		connectEl?: HTMLElement;
		readonly?: boolean;
		onViewDetails?: () => void;
	}

	let {
		vmcp,
		components,
		context,
		drag,
		onEdit,
		onConnect,
		onDelete,
		onUpdate,
		onSelectComponent,
		onReauthenticateComponent,
		usersMap,
		openSelectInstance,
		openDiff,
		openUpdateConfirm,
		openEditInstanceConfiguration,
		connectEl = $bindable(),
		readonly,
		onViewDetails
	}: Props = $props();

	let tools = $derived(getToolCounts(components));
	const roughEstimationText = m.vmcps_rough_tool_estimate();

	let componentRange = $derived.by(() => {
		if (components.length <= VMCP_COMPONENT_WINDOW_THRESHOLD) {
			return { start: 0, end: components.length };
		}
		return windowRange({
			viewTop: context.viewTop,
			viewBottom: context.viewBottom,
			originY: context.rowY,
			count: components.length,
			itemHeight: VMCP_COMPONENT_HEIGHT
		});
	});

	let owner = $derived(getVMcpCreator(vmcp, usersMap));
	const sharedViaProfile = $derived(
		Boolean(readonly) &&
			!profile.current.hasAdminAccess?.() &&
			hasAccessWithinSubjects(
				(vmcp.profiles ?? []).flatMap((item) => item.subjects),
				profile.current
			)
	);

	let connected = $derived(vmcpItemContext(vmcp).connected);
	// Components the user has authenticated with OAuth; only these offer reauthentication.
	let authenticatedComponents = $state<string[]>([]);
	// Only the latest request may update the status, so a slow, older response
	// cannot hide a component the user has since authenticated.
	let statusRequest = 0;

	async function refreshOAuthStatus(vmcpID: string, signal?: AbortSignal) {
		const request = ++statusRequest;
		try {
			const ids = await UserService.getVMCPOAuthStatus(vmcpID, { signal, dontLogErrors: true });
			if (!signal?.aborted && request === statusRequest && vmcpID === vmcp.id) {
				authenticatedComponents = ids;
			}
		} catch (err) {
			if (signal?.aborted || isAbortError(err) || request !== statusRequest) return;
			authenticatedComponents = [];
		}
	}

	$effect(() => {
		const vmcpID = vmcp.id;
		if (!onReauthenticateComponent || !connected) {
			authenticatedComponents = [];
			return;
		}
		const controller = new AbortController();
		void refreshOAuthStatus(vmcpID, controller.signal);

		// Users authenticate in another tab or window (the OAuth prompt, or an
		// external MCP client), so check again whenever they come back.
		const refreshWhenVisible = () => {
			if (document.visibilityState === 'visible') {
				void refreshOAuthStatus(vmcpID, controller.signal);
			}
		};
		document.addEventListener('visibilitychange', refreshWhenVisible);
		window.addEventListener('focus', refreshWhenVisible);
		return () => {
			controller.abort();
			document.removeEventListener('visibilitychange', refreshWhenVisible);
			window.removeEventListener('focus', refreshWhenVisible);
		};
	});

	function canReauthenticate(component: VMcpComponentView): component is VMcpComponentView & {
		id: string;
	} {
		return Boolean(
			onReauthenticateComponent && component.id && authenticatedComponents.includes(component.id)
		);
	}

	async function reauthenticateComponent(componentID: string) {
		try {
			await onReauthenticateComponent?.(componentID);
		} finally {
			await refreshOAuthStatus(vmcp.id);
		}
	}

	function componentSelectable(component: VMcpComponentView) {
		return Boolean(onSelectComponent) && !(sharedViaProfile && !component.toolOverrides?.length);
	}

	function chainDelay(index: number) {
		return Math.min(index, CHAIN_STAGGER_MAX_STEPS) * CHAIN_STAGGER_MS;
	}
</script>

<div
	style="--create-wire-ms: {CREATE_WIRE_DURATION_MS}ms"
	class="flex flex-col items-center md:flex-row md:items-center"
>
	{@render vmcpCard()}
	{@render chainWire(components.length !== 1)}
	<div class="relative flex flex-col items-center md:items-stretch">
		{#if components.length === 0}
			{@render emptyComponentBlock()}
		{:else}
			{#if componentRange.start > 0}
				<div
					class="shrink-0"
					style="height: {componentRange.start * VMCP_COMPONENT_HEIGHT}px"
					aria-hidden="true"
				></div>
			{/if}
			{#each components.slice(componentRange.start, componentRange.end) as component, sliceIndex (component.key)}
				{@const index = componentRange.start + sliceIndex}
				<div class="flex flex-col items-center md:flex-row md:items-stretch">
					{@render componentBranch(index, components.length)}
					<div class="pb-3">
						{@render componentBlock(component, index)}
					</div>
				</div>
			{/each}
			{#if componentRange.end < components.length}
				<div
					class="shrink-0"
					style="height: {(components.length - componentRange.end) * VMCP_COMPONENT_HEIGHT}px"
					aria-hidden="true"
				></div>
			{/if}
		{/if}
	</div>
</div>

{#snippet chainWire(showEndNode = true)}
	<div class="text-primary flex flex-col items-center md:hidden" aria-hidden="true">
		<span class="bg-current size-1.5 rounded-full opacity-70"></span>
		<div class="vmcp-wire-y"></div>
		{#if showEndNode}
			<span
				class="bg-current size-1.5 rounded-full translate-x-1"
				in:fade={{ delay: CREATE_WIRE_DURATION_MS, duration: 180 }}
			></span>
		{/if}
	</div>
	<div class="text-primary hidden items-center md:flex" aria-hidden="true">
		<span class="bg-current size-1.5 rounded-full opacity-70"></span>
		<div class="vmcp-wire-x"></div>
		{#if showEndNode}
			<span
				class="bg-current size-1.5 rounded-full translate-x-1"
				in:fade={{ delay: CREATE_WIRE_DURATION_MS, duration: 180 }}
			></span>
		{/if}
	</div>
{/snippet}

{#snippet componentBranch(index: number, total: number)}
	{@const delay = chainDelay(index)}
	{#if index > 0}
		<div
			class="text-primary flex flex-col items-center md:hidden"
			style="--wire-delay: {delay}ms"
			aria-hidden="true"
		>
			<div class="vmcp-wire-y"></div>
			<span
				class="bg-current size-1.5 rounded-full"
				in:fade={{ delay: delay + CREATE_WIRE_DURATION_MS, duration: 180 }}
			></span>
		</div>
	{/if}
	<div
		class="text-primary relative hidden w-14 shrink-0 self-stretch md:block lg:w-20"
		style="--wire-delay: {delay}ms"
		aria-hidden="true"
	>
		{#if total > 1}
			<div
				class={twMerge(
					'vmcp-trunk',
					index === 0 && 'vmcp-trunk-first',
					index === total - 1 && 'vmcp-trunk-last'
				)}
			></div>
		{/if}
		<div class="vmcp-branch"></div>
		<span
			class="bg-current absolute top-1/2 right-0 size-1.5 -translate-y-1/2 rounded-full"
			in:fade={{ delay: delay + CREATE_WIRE_DURATION_MS, duration: 180 }}
		></span>
	</div>
{/snippet}

{#snippet vmcpCard()}
	{@const linked = drag.isLinked(vmcp.id)}
	{@const name = vmcp.displayName || m.vmcps_untitled_vmcp()}
	<div class="translate-y-1">
		<div
			use:drag.vmcpTarget={vmcp.id}
			class={twMerge(
				'max-w-full w-xs shrink-0 rounded-lg translate-y-0 transition-transform',
				linked
					? 'vmcp-drop-target border-primary text-primary'
					: !readonly
						? 'p-0.5 aura text-primary'
						: 'p-0.5'
			)}
			in:fade={{ duration: 150 }}
		>
			<VMcpCard
				{vmcp}
				selectAriaLabel={!readonly ? m.vmcps_edit_named({ name }) : name}
				bind:connectEl
				{onConnect}
				hideTest
				{onDelete}
				{onUpdate}
				{openSelectInstance}
				{openDiff}
				{openUpdateConfirm}
				{openEditInstanceConfiguration}
				onEditDetails={!readonly ? onEdit : undefined}
				{onViewDetails}
				class={twMerge(
					'bg-base-100 dark:bg-base-300 dark:border-base-400 text-base-content relative gap-2 rounded-lg border border-transparent p-2 text-left shadow-sm transition-all duration-200',
					!readonly && 'cursor-pointer'
				)}
				{owner}
			>
				{#snippet icon()}
					{#if (vmcp.components ?? []).length > 0}
						<VMcpIcon
							components={vmcp.components.map((component) => ({
								name: component.name,
								icon: component.catalogEntry.manifest.icon
							}))}
						/>
					{:else}
						<div class="bg-primary/10 text-primary shrink-0 rounded-md p-2">
							<Layers class="size-5" />
						</div>
					{/if}
				{/snippet}
			</VMcpCard>
		</div>
		<div class="flex justify-between gap-4 pt-1 px-0.5">
			<p class="text-muted-content text-xs font-light">
				{m.vmcps_server_count({ count: vmcp.components.length })}
			</p>

			{#if tools}
				<p class="text-muted-content text-xs font-light items-center flex gap-1">
					{#if tools.total === 0}
						{m.vmcps_all_tools_enabled()}
					{:else}
						{tools.approximate
							? m.vmcps_tools_enabled_approx({ count: tools.enabled })
							: m.vmcps_tools_enabled({ count: tools.enabled })}
						{#if tools.approximate}
							<InfoTooltip
								class="pointer-events-auto relative z-10"
								text={roughEstimationText}
								placement="bottom-end"
							/>
						{/if}
					{/if}
				</p>
			{/if}
		</div>
	</div>
{/snippet}

{#snippet emptyComponentBlock()}
	{@const linked = drag.isComponentLinked(vmcp.id, 'empty')}
	<div
		use:drag.componentTarget={{ vmcpId: vmcp.id, key: 'empty' }}
		class={twMerge(
			'bg-base-100 dark:bg-base-300 dark:border-base-400 relative z-10 flex w-[min(20rem,calc(100vw-3rem))] flex-col rounded-lg border border-transparent p-5 shadow-md md:w-81',
			linked && 'vmcp-drop-target border-primary'
		)}
		role="region"
		aria-label={m.vmcps_mcp_servers_in_named({ name: vmcp.displayName || 'vMCP' })}
		in:fade={{ delay: CREATE_WIRE_DURATION_MS, duration: 200 }}
	>
		<p class="text-muted-content text-xs italic">
			{!readonly ? m.vmcps_no_servers_yet_drag() : m.vmcps_no_servers_yet()}
		</p>
	</div>
{/snippet}

{#snippet componentBlock(component: VMcpComponentView, index: number)}
	{@const selectable = componentSelectable(component)}
	<div
		class={twMerge(
			'relative p-0.5 text-transparent',
			selectable && 'hover:aura hover:aura-glow hover:text-primary hover:-translate-y-0.5'
		)}
	>
		{#if selectable}
			<button
				use:drag.componentTarget={{ vmcpId: vmcp.id, key: component.key }}
				class={twMerge(
					'text-base-content bg-base-100 dark:bg-base-300 dark:border-base-400 relative z-10 flex w-[min(20rem,calc(100vw-3rem))] flex-col rounded-lg border border-transparent p-2 shadow-md md:w-81 text-left items-start'
				)}
				aria-label={component.name}
				in:fade={{ delay: chainDelay(index) + CREATE_WIRE_DURATION_MS, duration: 200 }}
				onclick={() => onSelectComponent?.(component)}
			>
				{@render componentContent(component)}
			</button>
		{:else}
			<div
				class="text-base-content bg-base-100 dark:bg-base-300 dark:border-base-400 relative z-10 flex w-[min(20rem,calc(100vw-3rem))] flex-col rounded-lg border border-transparent p-2 shadow-md md:w-81 text-left items-start"
				in:fade={{ delay: chainDelay(index) + CREATE_WIRE_DURATION_MS, duration: 200 }}
			>
				{@render componentContent(component)}
			</div>
		{/if}
		{#if canReauthenticate(component)}
			<!-- A sibling of the card, not a child, because the card can itself be a button. -->
			<DotDotDot
				placement="bottom-start"
				class="text-base-content absolute top-2 right-2 z-20 size-8"
				classes={{ menu: 'min-w-48' }}
				ariaLabel={m.vmcps_deployments_actions_for_named({ name: component.name })}
			>
				<button class="menu-button" onclick={() => void reauthenticateComponent(component.id)}>
					<KeyRound class="size-4" />
					{m.vmcps_reauthenticate()}
				</button>
			</DotDotDot>
		{/if}
	</div>
{/snippet}

{#snippet componentContent(component: VMcpComponentView)}
	<div class={twMerge('mb-3 flex items-start gap-2', canReauthenticate(component) && 'pr-8')}>
		<div class="flex items-center gap-2">
			<McpServerIcon icon={component.icon} />
			<div class="min-w-0 grow">
				<p class="truncate text-sm font-semibold">{component.name}</p>
				{#if component.tunnelAssignmentError}
					<!-- Shown in place of the description so the block keeps its fixed height. The component keeps serving
					its current snapshot, so nothing else on it shows why it is not updated. -->
					<p class="text-warning line-clamp-2 text-xs" title={component.tunnelAssignmentError}>
						{m.vmcps_component_tunnel_blocked({ error: component.tunnelAssignmentError })}
					</p>
				{:else}
					<p class="text-muted-content line-clamp-2 text-xs">
						{component.description || m.vmcps_no_description()}
					</p>
				{/if}
			</div>
		</div>
	</div>
	{@render componentTools(component)}
{/snippet}

{#snippet componentTools(component: VMcpComponentView)}
	{@const withToolOverrides = component.toolOverrides}
	<div class="divider my-0 text-xs font-medium text-muted-content mb-2">{m.vmcps_tools()}</div>
	{#if withToolOverrides && withToolOverrides.length > 0}
		{@const total = withToolOverrides.length}
		{@const selectedCount = withToolOverrides.filter((tool) => tool.enabled === true).length}
		<p class="text-muted-content font-mono text-xs text-center w-full">
			{#if readonly}
				{total} total tools
			{:else}
				{m.vmcps_tools_selected_count({ selected: selectedCount, total })}
			{/if}
		</p>
	{:else}
		<p class="text-muted-content font-mono text-xs text-center w-full">
			{m.vmcps_all_tools_enabled_by_default()}
		</p>
	{/if}
{/snippet}
