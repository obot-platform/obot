<script lang="ts">
	import { page } from '$app/state';
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import Confirm from '$lib/components/Confirm.svelte';
	import ResponsiveDialog from '$lib/components/ResponsiveDialog.svelte';
	import CompositeEditTools from '$lib/components/mcp/composite/CompositeEditTools.svelte';
	import { m } from '$lib/i18n';
	import type { VMcpToolDialog, VMcpToolFlow } from '$lib/runes/vmcps/vmcpToolFlow.svelte';
	import { Group, UserService, type ToolOverride, type VMCPProfile } from '$lib/services';
	import { configurationWithRevealedValues, vmcpComponentId } from '$lib/services/vmcps/utils';
	import { profile } from '$lib/stores';
	import { goto } from '$lib/url';
	import McpServerIcon from './McpServerIcon.svelte';
	import VMcpComponentConfigurationDialog from './VMcpComponentConfigurationDialog.svelte';
	import VMcpComponentDetailsDialog from './VMcpComponentDetailsDialog.svelte';
	import VMcpComponentOAuth from './VMcpComponentOAuth.svelte';
	import VMcpToolsSetup from './VMcpToolsSetup.svelte';
	import { ArrowRightLeft, RefreshCcw, Server, Settings2 } from '@lucide/svelte';
	import { tick } from 'svelte';

	interface Props {
		flow: VMcpToolFlow;
		readonly?: boolean;
		// Names the administrator who authorized a component's preconfigured OAuth, from their user ID.
		userName?: (id: string) => string | undefined;
	}

	let { flow, readonly, userName }: Props = $props();
	let addedCreateDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let asIsButton = $state<HTMLButtonElement>();
	let setupDialog = $state<ReturnType<typeof VMcpToolsSetup>>();
	let editDialog = $state<ReturnType<typeof CompositeEditTools>>();
	let componentActionsDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let configurationDialog = $state<ReturnType<typeof VMcpComponentConfigurationDialog>>();
	let detailsDialog = $state<ReturnType<typeof VMcpComponentDetailsDialog>>();
	let oauthDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let renderedDialog: VMcpToolDialog | undefined;
	let synchronizing = false;
	let pendingAffectedProfiles = $state<VMCPProfile[]>([]);
	const isLastComponent = $derived((flow.modifyingVMcp?.components ?? []).length <= 1);
	const lastComponentTooltip = m.vmcps_requires_one_component();
	const otherComponentNames = $derived(
		(flow.modifyingVMcp?.components ?? [])
			.filter((component) => vmcpComponentId(component) !== flow.configuringComponentId)
			.map((component) => component.name)
	);

	async function openConfigureDialog() {
		const entry = flow.configuringEntry;
		if (!entry) return;

		const vmcp = flow.modifyingVMcp;
		const component = flow.configuringComponent;
		let configuration = component?.configuration;
		let configuredFields: string[] | undefined;
		const componentId = component && vmcpComponentId(component);
		if (vmcp && componentId && flow.canRevealComponentConfiguration()) {
			try {
				const revealed = await UserService.revealVMCP(vmcp.id, { dontLogErrors: true });
				configuration = configurationWithRevealedValues(
					configuration,
					revealed.components[componentId]
				);
			} catch {
				// Continue without revealed values when configuration is unavailable.
			}
		} else if (
			readonly &&
			profile.current.groups.includes(Group.ADMIN_READONLY) &&
			vmcp &&
			componentId &&
			configuration?.some((policy) => policy.policy === 'fixed' && !policy.secretBinding)
		) {
			try {
				({ configuredFields } = await UserService.getVMCPComponentConfigurationPresence(
					vmcp.id,
					componentId
				));
			} catch {
				// The service reports the error. The stored policies are still available to inspect.
			}
		}

		if (flow.dialog !== 'configure' || flow.configuringEntry !== entry) return;
		configurationDialog?.open(entry, {
			configuration,
			configuredFixedFields: configuredFields,
			isShared: Boolean(vmcp && !vmcp.userID),
			forceSingleUser: component?.forceSingleUser,
			submitLabel: flow.postCreateConfiguration ? m.core_next() : m.core_save(),
			errorMessage: m.vmcps_failed_to_update_configuration(),
			hideCancel: flow.postCreateConfiguration
		});
	}

	function openDialog(dialog: VMcpToolDialog | undefined) {
		if (dialog === 'added-create') {
			addedCreateDialog?.open();
			void tick().then(() => asIsButton?.focus({ focusVisible: true }));
		}
		if (dialog === 'setup') setupDialog?.open();
		if (dialog === 'edit') editDialog?.open();
		if (dialog === 'actions') componentActionsDialog?.open();
		if (dialog === 'configure' && flow.configuringEntry) {
			void openConfigureDialog();
		}
		if (dialog === 'details') {
			detailsDialog?.open({
				name: flow.configuringComponent?.name ?? '',
				toolPrefix: flow.configuringComponent?.toolPrefix ?? ''
			});
		}
		if (dialog === 'oauth') oauthDialog?.open();
	}

	function closeDialog(dialog: VMcpToolDialog | undefined) {
		if (dialog === 'added-create') addedCreateDialog?.close();
		if (dialog === 'setup') setupDialog?.close();
		if (dialog === 'edit') editDialog?.close();
		if (dialog === 'actions') componentActionsDialog?.close();
		if (dialog === 'configure') configurationDialog?.close();
		if (dialog === 'details') detailsDialog?.close();
		if (dialog === 'oauth') oauthDialog?.close();
	}

	function handleDialogClose(dialog: VMcpToolDialog) {
		if (synchronizing || flow.dialog !== dialog) return;
		flow.close();
	}

	function dialogReady(dialog: VMcpToolDialog | undefined) {
		if (!dialog) return true;
		if (dialog === 'added-create') return Boolean(addedCreateDialog);
		if (dialog === 'setup') return Boolean(setupDialog);
		if (dialog === 'edit') return Boolean(editDialog);
		if (dialog === 'actions') return Boolean(componentActionsDialog);
		if (dialog === 'configure') return Boolean(configurationDialog);
		if (dialog === 'details') return Boolean(detailsDialog);
		if (dialog === 'oauth') return Boolean(oauthDialog);
		return true;
	}

	function droppedToolNames(
		previous: ToolOverride[] | undefined,
		next: ToolOverride[] | undefined
	) {
		const previousByName = new Map((previous ?? []).map((tool) => [tool.name, tool]));
		const nextByName = new Map((next ?? []).map((tool) => [tool.name, tool]));
		// eslint-disable-next-line svelte/prefer-svelte-reactivity
		const dropped = new Set<string>();
		for (const [name, tool] of previousByName) {
			const updated = nextByName.get(name);
			const wasEnabled = tool.enabled !== false;
			const stillEnabled = Boolean(updated && updated.enabled !== false && !updated.removed);
			if ((wasEnabled && !stillEnabled) || !updated || updated.removed) dropped.add(name);
		}
		for (const [name, tool] of nextByName) {
			if (!previousByName.has(name) && (tool.removed || tool.enabled === false)) dropped.add(name);
		}
		return dropped;
	}

	function profilesAffectedByToolSave(
		componentId: string | undefined,
		previous: ToolOverride[] | undefined,
		next: ToolOverride[] | undefined,
		profiles: VMCPProfile[] | undefined
	) {
		if (!componentId || !profiles?.length) return [];
		const dropped = droppedToolNames(previous, next);
		if (dropped.size === 0) return [];
		return profiles.filter((profile) => {
			const allowed = profile.vmcpPermissions?.allowedComponents?.[componentId]?.allowedTools;
			return Array.isArray(allowed) && allowed.some((name) => dropped.has(name));
		});
	}

	async function saveAndOfferProfileUpdate(
		config: {
			toolPrefix?: string;
			toolOverrides?: ToolOverride[];
		},
		offerProfileUpdate: boolean
	) {
		const component = flow.configuringComponent;
		if (!component) return;
		const affected = offerProfileUpdate
			? profilesAffectedByToolSave(
					flow.configuringComponentId,
					component.toolOverrides,
					config.toolOverrides,
					flow.modifyingVMcp?.profiles
				)
			: [];
		const saved = await flow.saveTools({
			...component,
			toolPrefix: config.toolPrefix,
			toolOverrides: config.toolOverrides
		});
		if (saved && affected.length > 0) pendingAffectedProfiles = affected;
	}

	function openAffectedProfiles() {
		const targets = pendingAffectedProfiles;
		pendingAffectedProfiles = [];
		const url = new URL(page.url.toString());
		url.searchParams.set('view', 'profiles');
		const profileId = targets.length === 1 ? targets[0].name : null;
		if (profileId) {
			url.searchParams.set('profile', profileId);
		} else {
			url.searchParams.delete('profile');
		}
		goto(url, { reset: false, replace: true });
	}

	$effect(() => {
		const next = flow.dialog;
		if (next === renderedDialog) return;
		if (!dialogReady(next)) return;

		synchronizing = true;
		closeDialog(renderedDialog);
		renderedDialog = next;
		openDialog(next);
		queueMicrotask(() => (synchronizing = false));
	});
</script>

<Confirm
	show={Boolean(flow.pendingToolSearchRecommendation) && !flow.dialog}
	onsuccess={flow.enableToolSearch}
	oncancel={flow.dismissToolSearchRecommendation}
	type="info"
	title={m.vmcps_tool_search_prompt_title()}
	submitText={m.vmcps_tool_search_enable()}
	cancelText={m.vmcps_tool_search_keep_direct()}
	loading={flow.enablingToolSearch}
	classes={{ body: '[&_p]:text-sm [&_p]:font-normal' }}
	msg={flow.pendingToolSearchRecommendation?.approximate
		? m.vmcps_tool_search_prompt_preview()
		: m.vmcps_tool_search_prompt_description()}
>
	{#snippet titleContent()}
		<span class="font-normal">{m.vmcps_tool_search_prompt_title()}</span>
	{/snippet}
	{#snippet note()}
		{#if flow.toolSearchError}
			<p class="text-error text-sm" role="alert">{flow.toolSearchError}</p>
		{/if}
	{/snippet}
</Confirm>

<Confirm
	show={pendingAffectedProfiles.length > 0 && !flow.pendingToolSearchRecommendation}
	onsuccess={openAffectedProfiles}
	oncancel={() => (pendingAffectedProfiles = [])}
	type="info"
	title={m.vmcps_update_profiles_title()}
	submitText={pendingAffectedProfiles.length === 1
		? m.vmcps_update_profile()
		: m.vmcps_go_to_profiles()}
	cancelText={m.vmcps_skip()}
	msg={m.vmcps_update_profiles_msg()}
>
	{#snippet note()}
		<p class="text-sm font-light">
			{pendingAffectedProfiles.length === 1
				? m.vmcps_affected_profiles_note_one()
				: m.vmcps_affected_profiles_note_other()}
		</p>
	{/snippet}
</Confirm>

<Confirm
	show={Boolean(flow.pendingRemoval)}
	onsuccess={flow.removeComponent}
	oncancel={flow.cancelRemove}
	msg=""
	loading={flow.removing}
	title={m.vmcps_confirm_remove()}
>
	{#snippet note()}
		{m.vmcps_remove_confirm_prefix()}<b
			>{flow.pendingRemoval?.component.name ?? m.vmcps_this_server()}</b
		>{m.vmcps_remove_confirm_middle()}<b
			>{flow.pendingRemoval?.vmcp.displayName ?? m.vmcps_deployments_this_vmcp()}</b
		>{m.vmcps_remove_confirm_suffix()}
	{/snippet}
</Confirm>

<ResponsiveDialog
	animate="slide"
	class="md:w-lg"
	bind:this={addedCreateDialog}
	title={m.vmcps_add_tools()}
	onClose={() => handleDialogClose('added-create')}
>
	<div class="flex flex-col gap-4 p-4 md:p-0">
		{#if flow.dialog === 'added-create'}
			<div class="flex flex-col items-center gap-4">
				{@render serverHeading()}
				<p class="text-center text-sm font-light">
					{m.vmcps_how_set_up_tools()}
				</p>
			</div>
			<div class="flex w-full flex-col gap-4">
				<button
					bind:this={asIsButton}
					class="dark:bg-base-300 hover:bg-base-200 focus:bg-base-200 dark:hover:bg-base-400 dark:focus:bg-base-400 dark:border-base-400 border-base-300 group bg-base-100 flex cursor-pointer items-center gap-4 rounded-md border px-2 py-4 text-left transition-colors duration-300"
					onclick={flow.close}
				>
					<ArrowRightLeft
						class="text-muted-content size-12 shrink-0 pl-1 transition-colors group-hover:text-inherit group-focus:text-inherit"
					/>
					<div>
						<p class="mb-1 text-sm font-semibold">{m.vmcps_as_is()}</p>
						<span class="text-muted-content block text-xs leading-4">
							{m.vmcps_as_is_description()}
						</span>
					</div>
				</button>
				<button
					class="dark:bg-base-300 hover:bg-base-200 focus:bg-base-200 dark:hover:bg-base-400 dark:focus:bg-base-400 dark:border-base-400 border-base-300 group bg-base-100 flex cursor-pointer items-center gap-4 rounded-md border px-2 py-4 text-left transition-colors duration-300"
					onclick={flow.selectToolsForAdded}
				>
					<Settings2
						class="text-muted-content size-12 shrink-0 pl-1 transition-colors group-hover:text-inherit group-focus:text-inherit"
					/>
					<div>
						<p class="mb-1 text-sm font-semibold">
							{m.vmcps_managed()}
							<span class="text-muted-content font-normal">{m.vmcps_recommended_tag()}</span>
						</p>
						<span class="text-muted-content block text-xs leading-4">
							{m.vmcps_managed_description()}
						</span>
					</div>
				</button>
			</div>
		{/if}
	</div>
</ResponsiveDialog>

<VMcpToolsSetup
	bind:this={setupDialog}
	component={flow.configuringComponent}
	vmcpID={flow.modifyingVMcp?.id}
	refresh={flow.refresh}
	existingTools={flow.tools}
	existingToolPrefix={flow.existingToolPrefix}
	otherEffectiveNames={flow.otherEffectiveNames}
	suggestToolPrefix={flow.suggestToolPrefix}
	{readonly}
	onCancel={flow.close}
	onSuccess={(config) => {
		void saveAndOfferProfileUpdate(config, flow.refresh);
	}}
/>

<ResponsiveDialog
	class="md:w-sm"
	bind:this={componentActionsDialog}
	onClose={() => handleDialogClose('actions')}
>
	{#snippet titleContent()}
		<div class="flex items-center gap-2 font-semibold">
			{#if flow.configuringEntry?.manifest.icon}
				<McpServerIcon icon={flow.configuringEntry.manifest.icon} />
			{:else}
				<div class="icon">
					<Server class="size-6" />
				</div>
			{/if}
			{flow.configuringComponent?.name}
		</div>
	{/snippet}
	<div class="flex flex-col gap-2 md:px-0 px-4">
		<p class="text-sm text-center mb-3 md:mt-0 mt-4">{m.vmcps_what_would_you_like_to_do()}</p>
		<button class="btn btn-secondary w-full" onclick={() => flow.editDetails()}>
			{readonly ? m.vmcps_view_details() : m.vmcps_edit_details()}
		</button>
		<button
			class="btn btn-secondary w-full"
			onclick={() => flow.modifyToolsFromActions(Boolean(readonly))}
		>
			{readonly ? m.vmcps_view_tools() : m.vmcps_modify_tools()}
		</button>
		{#if flow.canSeeComponentConfiguration(Boolean(readonly))}
			<button class="btn btn-secondary w-full" onclick={flow.editConfiguration}>
				{readonly ? m.vmcps_view_configuration() : m.vmcps_change_configuration()}
			</button>
		{/if}
		{#if flow.canSeeComponentOAuth}
			<!-- Preconfigured OAuth is kept outside the manifest: administrators change it on a read-only vMCP too. -->
			<button class="btn btn-secondary w-full" onclick={flow.editOAuth}>
				{profile.current.isAdmin?.()
					? m.vmcps_preconfigured_oauth_manage()
					: m.vmcps_preconfigured_oauth_view()}
			</button>
		{/if}
		{#if !readonly}
			<div
				class="w-full"
				use:tooltip={isLastComponent
					? { text: lastComponentTooltip, disablePortal: true, placement: 'bottom' }
					: undefined}
			>
				<button
					class="btn btn-secondary hover:btn-error w-full"
					disabled={isLastComponent}
					onclick={flow.promptRemove}
				>
					{m.vmcps_remove_named({
						name: flow.configuringEntry?.manifest.name ?? m.vmcps_this_server()
					})}
				</button>
			</div>
		{/if}
	</div>
</ResponsiveDialog>

<ResponsiveDialog
	class="md:w-lg"
	bind:this={oauthDialog}
	onClose={() => handleDialogClose('oauth')}
>
	{#snippet titleContent()}
		<div class="flex items-center gap-2 font-semibold">
			{#if flow.configuringEntry?.manifest.icon}
				<McpServerIcon icon={flow.configuringEntry.manifest.icon} />
			{:else}
				<div class="icon">
					<Server class="size-6" />
				</div>
			{/if}
			{flow.configuringComponent?.name}
		</div>
	{/snippet}
	<div class="px-4 pb-4 md:p-0">
		<!-- Mounted only while open, so it reads the state afresh and stops waiting on an authorization when closed. -->
		{#if flow.dialog === 'oauth' && flow.modifyingVMcp && flow.configuringComponentId}
			<VMcpComponentOAuth
				vmcp={flow.modifyingVMcp}
				componentID={flow.configuringComponentId}
				{userName}
			/>
		{/if}
	</div>
</ResponsiveDialog>

<VMcpComponentDetailsDialog
	bind:this={detailsDialog}
	{readonly}
	otherNames={otherComponentNames}
	otherToolPrefixes={flow.otherToolPrefixes}
	otherEffectiveNames={flow.otherEffectiveNames}
	toolOverrides={flow.configuringComponent?.toolOverrides}
	onSave={flow.saveDetails}
	onClose={() => handleDialogClose('details')}
/>

<VMcpComponentConfigurationDialog
	bind:this={configurationDialog}
	{readonly}
	onNext={flow.saveConfiguration}
	onClose={() => handleDialogClose('configure')}
/>

<CompositeEditTools
	bind:this={editDialog}
	name={flow.configuringComponent?.name}
	configuringEntry={flow.configuringEntry}
	tools={flow.tools}
	profiles={flow.modifyingVMcp?.profiles}
	componentId={flow.configuringComponentId}
	toolPrefix={flow.toolPrefix}
	otherEffectiveNames={flow.otherEffectiveNames}
	{readonly}
	onCancel={flow.close}
	onClose={() => handleDialogClose('edit')}
	onSuccess={flow.saveEditedTools}
>
	{#snippet additionalActions()}
		<div class="flex items-center gap-3">
			<button
				onclick={() => flow.refreshTools()}
				class="btn-sm btn-outline btn not-hover:border-muted-content/50 not-hover:text-muted-content rounded-full hover:btn-primary hover:btn-outline"
			>
				<RefreshCcw class="size-4" />
				{m.vmcps_refresh_tools()}
			</button>
		</div>
	{/snippet}
</CompositeEditTools>

{#snippet serverHeading()}
	<span class="flex items-center gap-2 text-base font-semibold">
		{#if flow.addedServer?.component.catalogEntry?.manifest?.icon}
			<img src={flow.addedServer.component.catalogEntry.manifest.icon} alt="" class="size-6 icon" />
		{:else}
			<div class="icon">
				<Server class="size-6" />
			</div>
		{/if}
		{flow.addedServer?.component.name}
	</span>
{/snippet}
