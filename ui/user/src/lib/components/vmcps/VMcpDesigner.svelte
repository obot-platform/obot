<script lang="ts">
	import { page } from '$app/state';
	import Layout from '$lib/components/Layout.svelte';
	import ResponsiveDialog from '$lib/components/ResponsiveDialog.svelte';
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import CreateEditVMcp, {
		type VMcpCreateDraft
	} from '$lib/components/vmcps/CreateEditVMcp.svelte';
	import CreateVMcpButton from '$lib/components/vmcps/CreateVMcpButton.svelte';
	import McpServersSidebar from '$lib/components/vmcps/McpServersSidebar.svelte';
	import VMcpActions from '$lib/components/vmcps/VMcpActions.svelte';
	import VMcpCatalogSyncedIndicator from '$lib/components/vmcps/VMcpCatalogSyncedIndicator.svelte';
	import VMcpCreationHint from '$lib/components/vmcps/VMcpCreationHint.svelte';
	import VMcpDragOverlay from '$lib/components/vmcps/VMcpDragOverlay.svelte';
	import VMcpGraph from '$lib/components/vmcps/VMcpGraph.svelte';
	import VMcpGraphRow from '$lib/components/vmcps/VMcpGraphRow.svelte';
	import VMcpIntroduction from '$lib/components/vmcps/VMcpIntroduction.svelte';
	import VMcpProfiles from '$lib/components/vmcps/VMcpProfiles.svelte';
	import VMcpTester from '$lib/components/vmcps/VMcpTester.svelte';
	import VMcpToolDialogs from '$lib/components/vmcps/VMcpToolDialogs.svelte';
	import ViewModifyCatalogEntry from '$lib/components/vmcps/ViewModifyCatalogEntry.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { CREATE_VMCP_DROP_ID, createEntryDrag } from '$lib/runes/vmcps/entryDrag.svelte';
	import { vmcpItemContext } from '$lib/runes/vmcps/vmcpItem.svelte';
	import {
		claimCreationHintForVMcp,
		claimToolSetupForVMcp,
		createVMcpToolFlow,
		finishVMcpCreateHandoff,
		isVMcpCreateHandoffPending,
		markVMcpCreationHintSeen,
		peekQueuedToolSetupVMcp,
		queueCreationHintForCreatedVMcp,
		queueToolSetupForCreatedVMcp
	} from '$lib/runes/vmcps/vmcpToolFlow.svelte';
	import {
		Group,
		UserService,
		type MCPCatalogEntry,
		type OrgUser,
		type VMCP,
		type VMCPComponent,
		type VMCPConfigurationPolicy
	} from '$lib/services';
	import { MAX_TOOL_PREFIX_LENGTH, hasEditableFields } from '$lib/services/user/mcp';
	import { vmcpRowHeight } from '$lib/services/vmcps/camera';
	import { SHORT_DESCRIPTION_MAX_LENGTH } from '$lib/services/vmcps/constants';
	import type { VMcpConnectOptions } from '$lib/services/vmcps/types';
	import {
		appendComponentLabel,
		catalogConfigurationFields,
		catalogEntryToVMCPComponent,
		configurationRetainingOmittedRequired,
		isCatalogSyncedVMcp,
		mcpServerHostedUnavailable,
		mcpServerNeedsStaticOAuthConfiguration,
		resolveVMcpComponents,
		vmcpComponentId,
		vmcpManifest
	} from '$lib/services/vmcps/utils';
	import {
		notifications,
		mcpServersAndEntries,
		profile,
		responsive,
		version,
		vmcpInstances
	} from '$lib/stores';
	import { goto, setUrlParamAndUpdateUrl } from '$lib/url';
	import { vmcpComponentTarget, withoutVMcpComponentTarget } from '$lib/vmcpComponentLinks';
	import { Plus, Trash2 } from '@lucide/svelte';
	import { untrack } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		vmcp?: VMCP;
		onBack?: () => void;
		usersMap: Map<string, OrgUser>;
		isFirstVMcp?: boolean;
		showBackButton?: boolean;
		workspaceId?: string;
		loading?: boolean;
	}

	let {
		vmcp,
		onBack,
		usersMap,
		isFirstVMcp = false,
		showBackButton = true,
		workspaceId,
		loading = false
	}: Props = $props();

	let view = $derived(
		(page.url.searchParams.get('view') as 'graph' | 'profiles' | 'inspector' | undefined) ?? 'graph'
	);
	let showRightPanel = $state(responsive.isMobile ? false : true);
	let createEditVMcp = $state<ReturnType<typeof CreateEditVMcp>>();
	let profilesPanel = $state<ReturnType<typeof VMcpProfiles>>();
	let catalogEntryDialog = $state<ReturnType<typeof ViewModifyCatalogEntry>>();
	let refreshingTester = $state(false);
	let vmcpActions = $state<ReturnType<typeof VMcpActions>>();
	let rightPanelEl = $state<HTMLElement>();
	let graphCanvasEl = $state<HTMLElement>();
	let profilesTabEl = $state<HTMLButtonElement>();
	let testerTabEl = $state<HTMLButtonElement>();
	let connectButtonEl = $state<HTMLElement>();
	let creationHintQueued = $state(false);
	let rightPanelWidth = $state(0);
	let pendingEntryDrop = $state<{ vmcp?: VMCP }>();
	let pendingConfigurableCreate: { entry: MCPCatalogEntry; component: VMCPComponent } | undefined;
	let heldCreate:
		| {
				displayName: string;
				description: string;
				toolSearch: boolean;
				entry: MCPCatalogEntry;
				component: VMCPComponent;
		  }
		| undefined;
	let openConfigurationAfterCreateClose = false;
	let pendingComponentDrop = $state<{
		target: VMCP;
		entry: MCPCatalogEntry;
		component: VMCPComponent;
	}>();
	let duplicateComponentDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let pendingDuplicateComponent = $state<{
		target: VMCP;
		entry: MCPCatalogEntry;
		component: VMCPComponent;
		existingNames: string[];
		existingPrefixes: string[];
	}>();
	let duplicateComponentName = $state('');
	const toolFlow = createVMcpToolFlow();
	let openedModifyToolsFor: string | undefined;
	let openedComponentTarget: string | undefined;
	let selectedVMcp = $state<VMCP | undefined>(untrack(() => vmcp));

	let query = $derived(page.url.searchParams.get('query') ?? '');
	let composites = $derived(selectedVMcp ? [selectedVMcp] : []);
	let title = $derived(selectedVMcp?.displayName ?? m.vmcps_create_vmcp());
	let canCreateCatalogEntry = $derived(
		profile.current.isAdmin?.() || profile.current.groups.includes(Group.POWERUSER)
	);
	let isOwner = $derived(
		profile.current.id === selectedVMcp?.userID ||
			(!selectedVMcp?.userID && profile.current.hasAdminAccess?.())
	);
	// The Inspector can start a connection. For Read-Only Admins viewing a shared vMCP, require the
	// same profile grant that enables Connect on the vMCP card.
	let canAccessTester = $derived(
		Boolean(
			selectedVMcp?.id &&
			(isOwner || !selectedVMcp.userID) &&
			(profile.current.isAdmin?.() ||
				!profile.current.groups.includes(Group.ADMIN_READONLY) ||
				selectedVMcp.userID === profile.current.id ||
				vmcpItemContext(selectedVMcp).canConnect)
		)
	);
	let canAccessProfiles = $derived(isOwner && profile.current.hasAdminAccess?.());
	let hasEntries = $derived(mcpServersAndEntries.current.entries.length > 0);
	let canEdit = $derived(
		!selectedVMcp || profile.current.isAdmin?.() || profile.current.id === selectedVMcp.userID
	);
	let viewType = $derived(
		(view === 'profiles' && !canAccessProfiles) || (view === 'inspector' && !canAccessTester)
			? 'graph'
			: view
	);
	let componentDropPending = $state(false);
	let showDesignerLoading = $derived(
		(isVMcpCreateHandoffPending() || componentDropPending || loading) && !toolFlow.dialog
	);

	$effect(() => {
		selectedVMcp = vmcp;
	});

	toolFlow.setOnVMcpChanged((updated) => {
		selectedVMcp = updated;
	});

	$effect(() => {
		const created = selectedVMcp;
		if (!created || mcpServersAndEntries.current.loading) return;

		untrack(() => {
			if (!claimToolSetupForVMcp(created.id)) {
				const queued = peekQueuedToolSetupVMcp();
				if (!queued || queued === created.id) {
					finishVMcpCreateHandoff();
				}
				return;
			}
			toolFlow.handleVMcpCreated(created);
			if (!toolFlow.dialog) finishVMcpCreateHandoff();
		});
	});

	$effect(() => {
		if (toolFlow.dialog) {
			finishVMcpCreateHandoff();
			componentDropPending = false;
		}
	});

	$effect(() => {
		const created = selectedVMcp;
		if (!created || !isOwner || !canEdit) return;

		untrack(() => {
			if (claimCreationHintForVMcp(created.id)) {
				creationHintQueued = true;
			}
		});
	});

	$effect(() => {
		const target = selectedVMcp;
		const actions = vmcpActions;
		if (page.url.searchParams.get('connect') !== 'true' || !target?.id || !actions) return;

		untrack(() =>
			actions.openConnect(target, undefined, {
				connectReturn: 'designer',
				onDismissed: () => setUrlParamAndUpdateUrl(page.url, 'connect', undefined)
			})
		);
	});

	$effect(() => {
		const inspectorID = page.url.searchParams.get('inspector');
		const vmcp = selectedVMcp;
		if (!canAccessTester || !inspectorID || vmcp?.id !== inspectorID) return;

		untrack(() =>
			vmcpActions?.openConnect(vmcp, undefined, {
				connectReturn: 'inspector',
				onConnected: () => {
					setUrlParamAndUpdateUrl(page.url, 'inspector', undefined);
					goto(`/vmcps/${vmcp.id}?view=inspector`);
				},
				onDismissed: () => setUrlParamAndUpdateUrl(page.url, 'inspector', undefined)
			})
		);
	});

	$effect(() => {
		const componentID = page.url.searchParams.get('modify-tools');
		if (!componentID) {
			openedModifyToolsFor = undefined;
			return;
		}
		const vmcp = selectedVMcp;
		if (!vmcp?.id || openedModifyToolsFor === componentID) return;
		const match = vmcp.components?.find((component) => vmcpComponentId(component) === componentID);
		if (!canEdit || isCatalogSyncedVMcp(vmcp) || !match) {
			setUrlParamAndUpdateUrl(page.url, 'modify-tools', undefined);
			return;
		}

		openedModifyToolsFor = componentID;
		untrack(() => {
			toolFlow.editComponent(match, vmcp, {
				onDismissed: () => setUrlParamAndUpdateUrl(page.url, 'modify-tools', undefined)
			});
		});
	});

	// A link to a component's settings, such as one from the agent page for what keeps an agent from the
	// vMCP, opens them; closing them drops the link's parameters.
	$effect(() => {
		const target = vmcpComponentTarget(page.url);
		if (!target) {
			openedComponentTarget = undefined;
			return;
		}
		const vmcp = selectedVMcp;
		const key = `${target.componentID}|${target.settings ?? ''}`;
		if (!vmcp?.id || openedComponentTarget === key) return;
		const match = vmcp.components?.find(
			(component) => vmcpComponentId(component) === target.componentID
		);
		const clear = () => goto(withoutVMcpComponentTarget(page.url), { reset: false, replace: true });
		if (!match || !(canEdit || profile.current.hasAdminAccess?.())) {
			untrack(clear);
			return;
		}

		openedComponentTarget = key;
		untrack(() => {
			toolFlow.openComponent(match, vmcp, {
				settings: target.settings,
				readonly: !canEdit || isCatalogSyncedVMcp(vmcp),
				onDismissed: clear
			});
		});
	});

	let showCreationHint = $derived(
		creationHintQueued && !toolFlow.dialog && viewType === 'graph' && isOwner && canEdit
	);

	function componentManifestField(component: VMCPComponent, field: 'name' | 'shortDescription') {
		if (field === 'name') return component.name || component.catalogEntry?.manifest?.name;
		return component.catalogEntry?.manifest?.shortDescription;
	}

	const entryDrag = createEntryDrag({
		vmcps: () => composites,
		panelEl: () => rightPanelEl,
		canvasEl: () => graphCanvasEl,
		canvasDropId: () => selectedVMcp?.id ?? CREATE_VMCP_DROP_ID,
		openEntry: (entry) => openCatalogEntry(entry),
		createEntry: (target) => startCatalogEntryCreation(target),
		dropOnCreate: (entry) => handleDroppedOnCreate(entry),
		dropOnVMcp: (entry, target) => void handleDropped(entry, target),
		disabled: () => showDesignerLoading
	});

	$effect(() => {
		const el = rightPanelEl;
		if (!el) return;

		const observer = new ResizeObserver(() => {
			rightPanelWidth = el.getBoundingClientRect().width;
		});
		observer.observe(el);
		return () => observer.disconnect();
	});

	function openCatalogEntry(entry: MCPCatalogEntry) {
		void catalogEntryDialog?.open(entry);
	}

	function handleAddFromDetails(entry: MCPCatalogEntry) {
		if (responsive.isMobile) {
			showRightPanel = false;
		}
		if (selectedVMcp) {
			void handleDropped(entry, selectedVMcp);
			return;
		}
		handleDroppedOnCreate(entry);
	}

	function startCatalogEntryCreation(target?: { vmcp?: VMCP }) {
		if (!canEdit) return;
		pendingEntryDrop = target;
		catalogEntryDialog?.start(target ? { closeAfterCreate: true } : undefined);
	}

	async function handleCatalogEntryCreated(created: MCPCatalogEntry) {
		const pending = pendingEntryDrop;
		pendingEntryDrop = undefined;
		if (!pending) return;

		if (pending.vmcp) {
			await handleDropped(created, pending.vmcp);
			return;
		}

		handleDroppedOnCreate(created);
	}

	function componentWithoutConfigurationStep(component: VMCPComponent): VMCPComponent {
		return {
			...component,
			configuration: configurationRetainingOmittedRequired(component, [])
		};
	}

	function handleDroppedOnCreate(entry: MCPCatalogEntry) {
		if (!canEdit) return;
		if (
			mcpServerNeedsStaticOAuthConfiguration(entry) ||
			mcpServerHostedUnavailable(entry, version.current.engine)
		)
			return;
		const component = catalogEntryToVMCPComponent(entry);
		if (!hasEditableFields(catalogConfigurationFields(entry))) {
			pendingConfigurableCreate = undefined;
			createEditVMcp?.openCreate([componentWithoutConfigurationStep(component)]);
			return;
		}
		pendingConfigurableCreate = { entry, component };
		createEditVMcp?.openCreate([component]);
	}

	function handleCreateSubmit(draft: VMcpCreateDraft) {
		const pending = pendingConfigurableCreate;
		if (!pending) return false;

		heldCreate = {
			displayName: draft.displayName,
			description: draft.description,
			toolSearch: draft.toolSearch,
			entry: pending.entry,
			component: pending.component
		};
		pendingConfigurableCreate = undefined;
		openConfigurationAfterCreateClose = true;
		return true;
	}

	function handleCreateDialogClose() {
		if (!openConfigurationAfterCreateClose) {
			pendingConfigurableCreate = undefined;
			return;
		}

		openConfigurationAfterCreateClose = false;
		const held = heldCreate;
		if (!held) return;
		vmcpActions?.openConfiguration(held.entry, {
			isShared: Boolean(profile.current.isAdmin?.()),
			errorMessage: m.vmcps_failed_to_create()
		});
	}

	async function addComponentToVMcp(
		target: VMCP,
		entry: MCPCatalogEntry,
		component: VMCPComponent
	) {
		const latest = await UserService.getVMCP(target.id);
		const components = latest.components ?? [];

		const updated = await UserService.updateVMCP(latest.id, {
			...vmcpManifest(latest),
			displayName:
				appendComponentLabel(
					latest.displayName,
					components.map((existing) => componentManifestField(existing, 'name')),
					component.name || entry.manifest.name
				) ?? latest.displayName,
			description:
				appendComponentLabel(
					latest.description,
					components.map((existing) => componentManifestField(existing, 'shortDescription')),
					entry.manifest.shortDescription,
					SHORT_DESCRIPTION_MAX_LENGTH
				) ?? latest.description,
			components: [...components, component]
		});

		selectedVMcp = updated;
		notifications.add(
			m.vmcps_server_added_to({ server: entry.manifest.name ?? '', vmcp: updated.displayName }),
			'success'
		);
		toolFlow.offerToolSelection(component, updated);
		return updated;
	}

	function uniqueComponentName(base: string, existingNames: string[]) {
		const taken = new Set(existingNames.map((name) => name.trim()).filter(Boolean));
		const stem = base.trim();
		if (!taken.has(stem)) return stem;

		let suffix = 2;
		let candidate = `${stem} ${suffix}`;
		while (taken.has(candidate)) {
			suffix += 1;
			candidate = `${stem} ${suffix}`;
		}
		return candidate;
	}

	function duplicateComponentNameError(name: string, existingNames: string[]) {
		if (!name) return m.vmcps_component_name_required();
		if (existingNames.some((existing) => existing.trim() === name)) {
			return m.vmcps_component_name_taken({ name });
		}
	}

	function componentToolPrefix(name: string) {
		return (
			name
				.trim()
				.toLowerCase()
				.replace(/[^a-z0-9_]/g, '-') + '_'
		);
	}

	function duplicatePrefixError(name: string, existingPrefixes: string[]) {
		if (!name.trim()) return;
		const prefix = componentToolPrefix(name);
		if (existingPrefixes.some((existing) => existing.trim() === prefix)) {
			return m.mcps_composite_prefix_duplicate({ prefix });
		}
	}

	let duplicateNameError = $derived(
		pendingDuplicateComponent
			? duplicateComponentNameError(
					duplicateComponentName.trim(),
					pendingDuplicateComponent.existingNames
				)
			: undefined
	);
	let duplicatePrefixErrorMessage = $derived(
		pendingDuplicateComponent
			? duplicatePrefixError(
					duplicateComponentName.trim(),
					pendingDuplicateComponent.existingPrefixes
				)
			: undefined
	);
	let duplicatePrefixTooLong = $derived(
		componentToolPrefix(duplicateComponentName).length > MAX_TOOL_PREFIX_LENGTH
	);

	function openDuplicateComponentDialog(
		target: VMCP,
		entry: MCPCatalogEntry,
		component: VMCPComponent,
		components: VMCPComponent[]
	) {
		const existingNames = components.map((existing) => existing.name);
		const existingPrefixes = components
			.map((existing) => (existing.toolPrefix ?? '').trim())
			.filter(Boolean);
		pendingDuplicateComponent = { target, entry, component, existingNames, existingPrefixes };
		duplicateComponentName = uniqueComponentName(component.name, existingNames);
		duplicateComponentDialog?.open();
	}

	function dismissDuplicateComponentDialog() {
		pendingDuplicateComponent = undefined;
	}

	async function continueAddComponent(
		target: VMCP,
		entry: MCPCatalogEntry,
		component: VMCPComponent
	) {
		if (!hasEditableFields(catalogConfigurationFields(entry))) {
			componentDropPending = true;
			await addComponentToVMcp(target, entry, componentWithoutConfigurationStep(component));
			if (!toolFlow.dialog) componentDropPending = false;
			return;
		}

		pendingComponentDrop = { target, entry, component };
		componentDropPending = false;
		vmcpActions?.openConfiguration(entry, { isShared: !target.userID });
	}

	async function confirmDuplicateComponent() {
		const pending = pendingDuplicateComponent;
		if (!pending || duplicateNameError || duplicatePrefixErrorMessage || duplicatePrefixTooLong)
			return;

		const component = {
			...pending.component,
			name: duplicateComponentName.trim(),
			toolPrefix: componentToolPrefix(duplicateComponentName)
		};
		pendingDuplicateComponent = undefined;
		duplicateComponentDialog?.close();

		try {
			await continueAddComponent(pending.target, pending.entry, component);
		} catch {
			componentDropPending = false;
			notifications.add(m.vmcps_failed_to_add_server_to_vmcp());
		}
	}

	async function handleDropped(entry: MCPCatalogEntry, target: VMCP) {
		if (!canEdit) return;
		if (
			mcpServerNeedsStaticOAuthConfiguration(entry) ||
			mcpServerHostedUnavailable(entry, version.current.engine)
		)
			return;
		const component = catalogEntryToVMCPComponent(entry);
		componentDropPending = true;

		try {
			const latest = await UserService.getVMCP(target.id);
			const components = latest.components ?? [];
			if (
				components.some(
					(existing) => existing.mcpServerCatalogEntryID === component.mcpServerCatalogEntryID
				)
			) {
				componentDropPending = false;
				openDuplicateComponentDialog(latest, entry, component, components);
				return;
			}

			await continueAddComponent(latest, entry, component);
		} catch {
			componentDropPending = false;
			notifications.add(m.vmcps_failed_to_add_server_to_vmcp());
		}
	}

	function handleConfigurationDismiss() {
		heldCreate = undefined;
		pendingConfigurableCreate = undefined;
		pendingComponentDrop = undefined;
	}

	async function handleConfigurationNext(
		configuration: VMCPConfigurationPolicy[],
		forceSingleUser: boolean
	) {
		const held = heldCreate;
		if (held) {
			await createEditVMcp?.saveCreate({
				displayName: held.displayName,
				description: held.description,
				toolSearch: held.toolSearch,
				components: [
					{
						...held.component,
						configuration: configurationRetainingOmittedRequired(held.component, configuration),
						forceSingleUser
					}
				]
			});
			heldCreate = undefined;
			return;
		}

		const pending = pendingComponentDrop;
		if (!pending) return;
		componentDropPending = true;
		try {
			await addComponentToVMcp(pending.target, pending.entry, {
				...pending.component,
				configuration: configurationRetainingOmittedRequired(pending.component, configuration),
				forceSingleUser
			});
			pendingComponentDrop = undefined;
			if (!toolFlow.dialog) componentDropPending = false;
		} catch {
			componentDropPending = false;
			notifications.add(m.vmcps_failed_to_add_server_to_vmcp());
			throw new Error(m.vmcps_failed_to_add_server_to_vmcp());
		}
	}

	function handleVMcpCreated(created: VMCP) {
		queueToolSetupForCreatedVMcp(created.id);
		if (isFirstVMcp) queueCreationHintForCreatedVMcp(created.id);
		goto(`/vmcps/${created.id}`, { replaceState: true });
	}

	function dismissCreationHint() {
		creationHintQueued = false;
		markVMcpCreationHintSeen();
	}

	function vmcpComponents(target: VMCP) {
		return resolveVMcpComponents(target);
	}

	function handleConnectVMcp(vmcp: VMCP, options?: VMcpConnectOptions) {
		vmcpActions?.openConnect(vmcp, undefined, { connectReturn: 'designer', ...options });
	}

	async function refreshTester(vmcpID: string) {
		refreshingTester = true;
		try {
			// Readiness belongs to the vMCP, not its user instance. Refresh both after
			// launch/OAuth before the tester checks whether it can connect.
			const [updated] = await Promise.all([UserService.getVMCP(vmcpID), vmcpInstances.refresh()]);
			if (selectedVMcp?.id === vmcpID) selectedVMcp = updated;
		} catch {
			notifications.add(m.vmcps_failed_to_refresh_status());
		} finally {
			refreshingTester = false;
		}
	}

	const updateSearchQuery = (value: string) => {
		setUrlParamAndUpdateUrl(page.url, 'query', value);
	};

	// The administrator who authorized a component's preconfigured OAuth, by the name the directory has
	// for them.
	function adminName(id: string) {
		const user = usersMap.get(id);
		return user ? (user.displayName ?? user.email ?? user.username ?? user.id) : undefined;
	}

	function handleBack() {
		if (profilesPanel?.leaveEditor()) return;
		if (onBack) {
			onBack();
		} else if (history.length > 1) {
			history.back();
		} else {
			goto('/vmcps', { replaceState: true });
		}
	}

	$effect(() => {
		if (responsive.isMobile) {
			showRightPanel = true;
		}
	});
</script>

<Layout
	classes={{
		container: 'p-0 md:px-0 min-h-0',
		childrenContainer: 'max-w-full',
		collapsedSidebarHeaderContent: 'p-4 pb-0'
	}}
	{title}
	{showBackButton}
	onBackButtonClick={handleBack}
>
	{#snippet titleContent()}
		{title}
		{#if selectedVMcp}
			<VMcpCatalogSyncedIndicator vmcp={selectedVMcp} iconClass="size-5" class="size-5" />
		{/if}
	{/snippet}
	<div
		class="@container dark:from-base-300 to-base-200 relative h-full min-h-0 w-full overflow-y-auto default-scrollbar-thin bg-radial-[at_50%_50%] from-gray-50 dark:to-black"
		aria-busy={showDesignerLoading}
	>
		{#if showDesignerLoading}
			<div
				class="bg-base-200/70 dark:bg-black/60 absolute inset-0 z-60 flex items-center justify-center"
				role="status"
				aria-label={loading ? m.vmcps_loading_designer() : m.vmcps_setting_up_tools()}
			>
				<Loading class="size-8" />
			</div>
		{/if}

		{#if (isOwner || canAccessTester) && !responsive.isMobile}
			{@render toggleSubview()}
			<VMcpCreationHint
				show={showCreationHint}
				profilesAnchorEl={profilesTabEl}
				testerAnchorEl={testerTabEl}
				connectAnchorEl={connectButtonEl}
				includeProfiles={Boolean(profile.current.hasAdminAccess?.())}
				includeTester={Boolean(selectedVMcp?.id)}
				includeConnect={Boolean(selectedVMcp)}
				onDismiss={dismissCreationHint}
			/>
		{/if}
		{#if viewType === 'profiles'}
			<VMcpProfiles
				bind:this={profilesPanel}
				vmcp={selectedVMcp}
				{toolFlow}
				onUpdated={(updated) => {
					selectedVMcp = updated;
				}}
				readonly={!canEdit || isCatalogSyncedVMcp(selectedVMcp)}
			/>
		{:else if viewType === 'inspector'}
			{#if selectedVMcp}
				<div class="flex h-full min-h-0 flex-col p-3 pt-14">
					<VMcpTester
						vmcp={selectedVMcp}
						loading={refreshingTester}
						onLaunch={() => {
							if (!selectedVMcp) return;
							const vmcpID = selectedVMcp.id;
							refreshingTester = true;
							handleConnectVMcp(selectedVMcp, {
								onConnected: () => {
									void refreshTester(vmcpID);
								},
								onDismissed: () => {
									refreshingTester = false;
								}
							});
						}}
						openEditInstanceConfiguration={(target, instance) => {
							if (!selectedVMcp) return;
							const vmcpID = selectedVMcp.id;
							vmcpActions?.openEditInstanceConfiguration(target, instance, {
								connectReturn: 'designer',
								onConnected: () => {
									void refreshTester(vmcpID);
								}
							});
						}}
					/>
				</div>
			{/if}
		{:else}
			<VMcpGraph
				bind:viewportEl={graphCanvasEl}
				item={selectedVMcp}
				dragActive={entryDrag.active}
				estimateHeight={(item) => vmcpRowHeight(vmcpComponents(item).length)}
			>
				{#snippet row(item, ctx)}
					<VMcpGraphRow
						vmcp={item}
						components={vmcpComponents(item)}
						context={ctx}
						drag={entryDrag}
						onEdit={canEdit ? () => createEditVMcp?.openEdit(item) : undefined}
						onViewDetails={!canEdit && profile.current.hasAdminAccess?.()
							? () => createEditVMcp?.openView(item)
							: undefined}
						onConnect={(options) => handleConnectVMcp(item, options)}
						onDelete={canEdit ? () => createEditVMcp?.openDelete(item) : undefined}
						openSelectInstance={vmcpActions?.openSelectInstance}
						openDiff={vmcpActions?.openDiff}
						openUpdateConfirm={vmcpActions?.openUpdateConfirm}
						openEditInstanceConfiguration={(vmcp, instance) =>
							vmcpActions?.openEditInstanceConfiguration(vmcp, instance, {
								connectReturn: 'designer'
							})}
						onUpdate={(updated) => {
							selectedVMcp = updated;
						}}
						onSelectComponent={(component) => toolFlow.openComponent(component, item)}
						onReauthenticateComponent={(componentID) =>
							vmcpActions?.reauthenticateComponent(item, componentID) ?? Promise.resolve()}
						bind:connectEl={connectButtonEl}
						{usersMap}
						readonly={!canEdit}
					/>
				{/snippet}
				{#snippet empty()}
					<CreateVMcpButton drag={entryDrag} />
				{/snippet}
				{#snippet actions()}
					{#if selectedVMcp && canEdit && !isCatalogSyncedVMcp(selectedVMcp)}
						<div
							class="bg-base-100/80 dark:bg-base-300/80 flex gap-1 rounded-md border border-transparent p-1 shadow-sm"
							data-vmcp-ui
							role="toolbar"
							tabindex="-1"
							aria-label={m.vmcps_vmcp_actions()}
							onpointerdown={(event) => event.stopPropagation()}
						>
							<IconButton
								class="btn-sm"
								variant="danger"
								tooltip={{ text: m.vmcps_delete_vmcp(), placement: 'bottom' }}
								onclick={() => {
									if (!selectedVMcp) return;
									createEditVMcp?.openDelete(selectedVMcp);
								}}
							>
								<Trash2 class="size-4" />
							</IconButton>
						</div>
					{/if}
				{/snippet}
			</VMcpGraph>
		{/if}
	</div>
	{#if responsive.isMobile && !showRightPanel && viewType === 'graph'}
		<div class="fixed bottom-0 left-0 z-50 flex justify-center w-full py-4">
			<button
				class="btn btn-primary"
				onclick={() => {
					showRightPanel = true;
				}}
			>
				<Plus class="size-4" />
				{m.vmcps_add_mcp_servers()}
			</button>
		</div>
	{/if}
	{#snippet rightSidebar()}
		{#if canEdit && !isCatalogSyncedVMcp(selectedVMcp) && viewType === 'graph' && (!responsive.isMobile || (responsive.isMobile && showRightPanel && (canCreateCatalogEntry || hasEntries)))}
			<McpServersSidebar
				bind:panelEl={rightPanelEl}
				bind:open={showRightPanel}
				drag={entryDrag}
				{query}
				onSearch={updateSearchQuery}
				canCreateEntry={canCreateCatalogEntry}
			/>
		{/if}
	{/snippet}
</Layout>

{#snippet toggleSubview()}
	<div class={twMerge('p-2 w-fit', viewType !== 'profiles' && 'absolute z-40 top-0 left-0')}>
		<div class="tabs tabs-box bg-base-100 shadow-sm dark:bg-base-300">
			<button
				class={twMerge(
					'tab text-xs min-w-24',
					viewType === 'graph' && 'tab-active bg-base-300 dark:bg-base-100'
				)}
				onclick={() => {
					setUrlParamAndUpdateUrl(page.url, 'view', 'graph');
				}}>{m.vmcps_designer()}</button
			>
			{#if canAccessProfiles}
				<button
					bind:this={profilesTabEl}
					class={twMerge(
						'tab text-xs min-w-24',
						viewType === 'profiles' && 'tab-active bg-base-300 dark:bg-base-100'
					)}
					onclick={() => {
						setUrlParamAndUpdateUrl(page.url, 'view', 'profiles');
					}}
				>
					{m.vmcps_profiles()}
				</button>
			{/if}
			{#if canAccessTester}
				<button
					bind:this={testerTabEl}
					class={twMerge(
						'tab text-xs min-w-24',
						viewType === 'inspector' && 'tab-active bg-base-300 dark:bg-base-100'
					)}
					onclick={() => {
						setUrlParamAndUpdateUrl(page.url, 'view', 'inspector');
					}}>{m.vmcps_inspector()}</button
				>
			{/if}
		</div>
	</div>
{/snippet}

<VMcpDragOverlay drag={entryDrag} />

<VMcpToolDialogs
	flow={toolFlow}
	readonly={!canEdit || isCatalogSyncedVMcp(selectedVMcp)}
	userName={adminName}
/>

<VMcpActions
	bind:this={vmcpActions}
	onConfigurationNext={handleConfigurationNext}
	onConfigurationDismiss={handleConfigurationDismiss}
/>

<CreateEditVMcp
	bind:this={createEditVMcp}
	onCreate={handleCreateSubmit}
	onClose={handleCreateDialogClose}
	onCreated={handleVMcpCreated}
	onDeleted={() => {
		goto('/vmcps', { replaceState: true });
	}}
	onUpdated={(updated) => {
		selectedVMcp = updated;
	}}
/>

<ViewModifyCatalogEntry
	bind:this={catalogEntryDialog}
	rightOffsetWidth={rightPanelWidth}
	onCreated={handleCatalogEntryCreated}
	onAddToVMcp={canEdit ? handleAddFromDetails : undefined}
	addToVMcpLabel={selectedVMcp ? m.vmcps_add_to_vmcp() : m.vmcps_create_vmcp()}
	{workspaceId}
/>

<VMcpIntroduction show={isFirstVMcp && !selectedVMcp && canEdit && viewType === 'graph'} />

<ResponsiveDialog
	bind:this={duplicateComponentDialog}
	class="md:max-w-sm"
	title={m.vmcps_component_already_added()}
	onClose={dismissDuplicateComponentDialog}
>
	<form
		class="flex flex-col gap-4 pt-2 px-4 md:px-0"
		onsubmit={(event) => {
			event.preventDefault();
			void confirmDuplicateComponent();
		}}
	>
		<p class="text-sm font-light">
			{m.vmcps_component_already_added_description({
				name:
					pendingDuplicateComponent?.entry.manifest.name ??
					pendingDuplicateComponent?.component.name ??
					''
			})}
		</p>
		<div class="flex flex-col gap-1">
			<input
				id="duplicate-component-name"
				class="text-input-filled"
				aria-label={m.vmcps_component_name()}
				bind:value={duplicateComponentName}
				maxlength={MAX_TOOL_PREFIX_LENGTH - 1}
				autocomplete="off"
				required
			/>
			<div class="min-h-8">
				{#if duplicateNameError}
					<p class="text-error text-xs" role="alert">{duplicateNameError}</p>
				{:else if duplicatePrefixErrorMessage}
					<p class="text-error text-xs" role="alert">{duplicatePrefixErrorMessage}</p>
				{:else if duplicatePrefixTooLong}
					<p class="text-error text-xs" role="alert">
						Tool prefixes must be {MAX_TOOL_PREFIX_LENGTH} characters or fewer.
					</p>
				{:else}
					<p class="text-xs text-gray-500">{m.vmcps_component_name_prefix_hint()}</p>
				{/if}
			</div>
		</div>
		<div class="flex justify-end gap-2">
			<button type="button" class="btn btn-ghost" onclick={() => duplicateComponentDialog?.close()}>
				{m.common_cancel()}
			</button>
			<button
				type="submit"
				class="btn btn-primary"
				disabled={Boolean(
					duplicateNameError || duplicatePrefixErrorMessage || duplicatePrefixTooLong
				)}
			>
				{m.core_continue()}
			</button>
		</div>
	</form>
</ResponsiveDialog>

<svelte:head>
	<title>Obot | {title}</title>
</svelte:head>
