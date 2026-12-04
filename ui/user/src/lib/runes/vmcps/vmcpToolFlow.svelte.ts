import { m } from '$lib/i18n';
import { hasSeenTimestamp, markSeenTimestamp } from '$lib/localstate';
import {
	UserService,
	type CompositeServerToolRow,
	type MCPCatalogEntry,
	type ToolOverride,
	type VMCP,
	type VMCPComponent,
	type VMCPConfigurationPolicy
} from '$lib/services';
import {
	MAX_TOOL_NAME_LENGTH,
	MAX_TOOL_PREFIX_LENGTH,
	deriveToolPrefix,
	effectiveToolName,
	toolOverridesFromRows
} from '$lib/services/user/mcp';
import {
	catalogConfigurationFields,
	getToolCounts,
	hasSensitiveCatalogValue,
	hasVMcpComponentConfiguration,
	resolveVMcpComponents,
	vmcpComponentId,
	vmcpManifest
} from '$lib/services/vmcps/utils';
import { notifications, profile } from '$lib/stores';
import type { VMcpComponentSettings } from '$lib/vmcpComponentLinks';
import { SvelteSet } from 'svelte/reactivity';

export type VMcpToolDialog =
	| 'added-create'
	| 'setup'
	| 'edit'
	| 'actions'
	| 'configure'
	| 'details'
	| 'oauth';

interface PendingAddedServer {
	component: VMCPComponent;
	vmcp: VMCP;
}

interface PendingRemoval {
	component: {
		id?: string;
		name?: string;
		description?: string;
		icon?: string;
	};
	vmcp: VMCP;
}

/**
 * Handover from the page that creates a vMCP to the page that shows it. Creating navigates to the
 * new vMCP, which unmounts the flow that would have opened the tool dialogs, so the id is parked
 * here for the next flow to claim once it is mounted.
 */
let vmcpAwaitingToolSetup: string | undefined;
let vmcpAwaitingCreationHint: string | undefined;
let vmcpCreateHandoffPending = $state(false);

export const VMCP_CREATION_HINT_STORAGE_KEY = '@obot/seen-vmcp-creation-hint';

export function hasSeenVMcpCreationHint(storageKey = VMCP_CREATION_HINT_STORAGE_KEY): boolean {
	return hasSeenTimestamp(storageKey, profile.current?.created);
}

export function markVMcpCreationHintSeen(storageKey = VMCP_CREATION_HINT_STORAGE_KEY) {
	markSeenTimestamp(storageKey);
}

export function queueToolSetupForCreatedVMcp(id: string) {
	vmcpAwaitingToolSetup = id;
	vmcpCreateHandoffPending = true;
}

/** Claims the queued setup, if it is for this vMCP. Only ever succeeds once per creation. */
export function claimToolSetupForVMcp(id: string) {
	if (!id || vmcpAwaitingToolSetup !== id) return false;
	vmcpAwaitingToolSetup = undefined;
	return true;
}

export function peekQueuedToolSetupVMcp() {
	return vmcpAwaitingToolSetup;
}

export function isVMcpCreateHandoffPending() {
	return vmcpCreateHandoffPending;
}

export function finishVMcpCreateHandoff() {
	vmcpCreateHandoffPending = false;
}

export function queueCreationHintForCreatedVMcp(id: string) {
	if (hasSeenVMcpCreationHint()) return;
	vmcpAwaitingCreationHint = id;
}

export function claimCreationHintForVMcp(id: string) {
	if (hasSeenVMcpCreationHint()) return false;
	if (!id || vmcpAwaitingCreationHint !== id) return false;
	vmcpAwaitingCreationHint = undefined;
	return true;
}

function catalogEntryForComponent(component: VMCPComponent): MCPCatalogEntry | undefined {
	const manifest = component.catalogEntry?.manifest;
	if (!manifest) return undefined;
	return {
		id: component.mcpServerCatalogEntryID,
		created: new Date(0).toISOString(),
		manifest,
		isCatalogEntry: true,
		type: 'catalog-entry',
		unsupportedTools: component.catalogEntry?.unsupportedTools
	};
}

function toolRowsFromComponent(component: VMCPComponent): CompositeServerToolRow[] {
	const id = vmcpComponentId(component);
	const preview = component.catalogEntry?.manifest?.toolPreview ?? [];
	const previewByName = new Map(preview.map((tool) => [tool.name, tool]));
	const overrides = component.toolOverrides ?? [];
	const sourceTools: ToolOverride[] =
		overrides.length > 0 ? overrides : preview.map((tool) => ({ name: tool.name }));

	return sourceTools.map((override) => {
		const previewTool = previewByName.get(override.name);
		const description = override.description ?? previewTool?.description;
		return {
			id: `${id}-${override.name}`,
			name: override.name,
			overrideName: (override.overrideName || '').trim() || override.name,
			description,
			overrideDescription: (override.overrideDescription || '').trim() || description,
			enabled: overrides.length === 0 || override.enabled === true
		};
	});
}

/**
 * Owns the state machine for choosing, editing, refreshing, and removing tools on a vMCP.
 * Dialog rendering is kept in VMcpToolDialogs; this module owns transitions and persistence.
 */
export function createVMcpToolFlow() {
	let dialog = $state<VMcpToolDialog>();
	let addedServer = $state<PendingAddedServer>();
	let pendingRemoval = $state<PendingRemoval>();
	let removing = $state(false);
	let modifyingVMcp = $state<VMCP>();
	let configuringEntry = $state<MCPCatalogEntry>();
	let configuringComponentId = $state<string>();
	let configuringComponent = $state<VMCPComponent>();
	let tools = $state<CompositeServerToolRow[]>([]);
	let toolPrefix = $state<string>();
	let modifyingExistingComponent = $state(false);
	let refreshToolsRequested = $state(false);
	let collecting = $state(false);
	let collectTools: ((config: VMCPComponent) => void) | undefined;
	let onVMcpChanged: ((vmcp: VMCP) => void) | undefined;
	let postCreateConfiguration = $state(false);
	let pendingToolSearchRecommendation = $state<{ vmcp: VMCP; approximate: boolean }>();
	let enablingToolSearch = $state(false);
	let toolSearchError = $state<string>();
	const recommendedVMcpIDs = new SvelteSet<string>();

	const otherComponents = $derived(
		(modifyingVMcp?.components ?? []).filter(
			(component) => vmcpComponentId(component) !== configuringComponentId
		)
	);
	const otherEffectiveNames = $derived(
		otherComponents.flatMap((component) =>
			toolRowsFromComponent(component)
				.filter((row) => row.enabled)
				.map((row) => effectiveToolName(row.name, row.overrideName, component.toolPrefix))
		)
	);
	const otherToolPrefixes = $derived(
		otherComponents.map((component) => (component.toolPrefix ?? '').trim()).filter(Boolean)
	);
	const existingToolPrefix = $derived(
		(modifyingVMcp?.components ?? []).find(
			(component) => vmcpComponentId(component) === configuringComponentId
		)?.toolPrefix
	);
	const excludedComponentIds = $derived([
		...(modifyingVMcp?.components ?? []).map(vmcpComponentId),
		...(modifyingVMcp ? [modifyingVMcp.id] : [])
	]);

	function clearConfiguration() {
		modifyingVMcp = undefined;
		configuringEntry = undefined;
		configuringComponentId = undefined;
		configuringComponent = undefined;
		toolPrefix = undefined;
		tools = [];
		modifyingExistingComponent = false;
		refreshToolsRequested = false;
		collecting = false;
		collectTools = undefined;
		postCreateConfiguration = false;
	}

	let onDialogDismissed: (() => void) | undefined;

	function close() {
		const dismissed = onDialogDismissed;
		onDialogDismissed = undefined;
		dialog = undefined;
		addedServer = undefined;
		clearConfiguration();
		dismissed?.();
	}

	function configure(vmcp: VMCP, component: VMCPComponent, existing: boolean, refresh = false) {
		const id = vmcpComponentId(component);
		const entry = catalogEntryForComponent(component);
		if (!id || !entry) {
			notifications.add(m.vmcps_could_not_load_server_tools());
			return false;
		}
		refreshToolsRequested = refresh;
		modifyingExistingComponent = existing;
		modifyingVMcp = vmcp;
		configuringEntry = entry;
		configuringComponentId = id;
		configuringComponent = component;
		toolPrefix = component.toolPrefix ?? '';
		tools = toolRowsFromComponent(component);
		return true;
	}

	function openSetup(vmcp: VMCP, component: VMCPComponent, existing = false, refresh = false) {
		if (!configure(vmcp, component, existing, refresh)) return false;
		dialog = 'setup';
		return true;
	}

	function openEdit(vmcp: VMCP, component: VMCPComponent) {
		if (!configure(vmcp, component, true)) return false;
		dialog = 'edit';
		return true;
	}

	function findComponent(vmcp: VMCP, id?: string) {
		return (vmcp.components ?? []).find((candidate) => vmcpComponentId(candidate) === id);
	}

	/**
	 * Fetches this component's tools, opens the tool editor, and returns the chosen
	 * overrides without writing them onto the vMCP.
	 */
	function collectComponentTools(
		component: VMCPComponent,
		vmcp: VMCP,
		onCollected: (config: VMCPComponent) => void
	) {
		if (!configure(vmcp, component, true)) return;
		collecting = true;
		collectTools = onCollected;
		dialog = 'setup';
	}

	/**
	 * Opens a component's settings: the list of what can be done with it or, when `settings` names one
	 * the viewer can see, that dialog directly.
	 */
	function openComponent(
		component: { id?: string },
		vmcp: VMCP,
		options?: { settings?: VMcpComponentSettings; readonly?: boolean; onDismissed?: () => void }
	) {
		const raw = findComponent(vmcp, component.id);
		if (!raw || !configure(vmcp, raw, true)) return false;
		if (options?.settings === 'oauth' && canSeeComponentOAuth()) {
			dialog = 'oauth';
		} else if (
			options?.settings === 'configuration' &&
			canSeeComponentConfiguration(Boolean(options.readonly))
		) {
			dialog = 'configure';
		} else {
			dialog = 'actions';
		}
		onDialogDismissed = options?.onDismissed;
		return true;
	}

	/** Skip the actions chooser: setup when there are no stored overrides, otherwise edit them. */
	function editComponent(
		component: { id?: string },
		vmcp: VMCP,
		options?: { onDismissed?: () => void }
	) {
		const raw = findComponent(vmcp, component.id);
		if (!raw) return;
		const opened = raw.toolOverrides?.length ? openEdit(vmcp, raw) : openSetup(vmcp, raw, true);
		if (opened) onDialogDismissed = options?.onDismissed;
	}

	/** Skip the actions chooser and prompt to remove this component from the vMCP. */
	function promptRemoveComponent(
		component: { id?: string; name?: string; description?: string; icon?: string },
		vmcp: VMCP
	) {
		if (!component.id || (vmcp.components ?? []).length <= 1) return;
		pendingRemoval = { component, vmcp };
		dialog = undefined;
	}

	function persistedAddedComponent(component: VMCPComponent, vmcp: VMCP) {
		const components = vmcp.components ?? [];
		if (component.id) {
			const byId = components.find((candidate) => candidate.id === component.id);
			if (byId) return byId;
		}
		return components.find((candidate) => candidate.name === component.name) ?? component;
	}

	function offerToolSelection(component: VMCPComponent, vmcp: VMCP) {
		addedServer = { component: persistedAddedComponent(component, vmcp), vmcp };
		dialog = 'added-create';
	}

	function offerToolsAfterCreate(vmcp: VMCP, component: VMCPComponent, entry?: MCPCatalogEntry) {
		if (entry) {
			offerToolSelection(component, vmcp);
			return;
		}
		openSetup(vmcp, component);
	}

	function handleVMcpCreated(vmcp: VMCP) {
		const firstComponent = vmcp.components?.[0];
		if (!firstComponent) return;
		const entry = catalogEntryForComponent(firstComponent);
		offerToolsAfterCreate(vmcp, firstComponent, entry);
	}

	function selectToolsForAdded() {
		const pending = addedServer;
		addedServer = undefined;
		dialog = undefined;
		if (!pending) return;

		openSetup(pending.vmcp, persistedAddedComponent(pending.component, pending.vmcp));
	}

	function suggestToolPrefix(rows: CompositeServerToolRow[]) {
		if (modifyingExistingComponent || !configuringComponent) return '';
		const siblingNames = new SvelteSet(otherEffectiveNames);
		const names = rows
			.filter((row) => row.enabled && !row.removed)
			.map((row) => effectiveToolName(row.name, row.overrideName, undefined));
		if (!names.some((name) => siblingNames.has(name))) return '';

		const stem = deriveToolPrefix(configuringComponent.name).slice(0, -1) || 'server';
		const maxPrefixLength = names.reduce(
			(limit, name) => Math.min(limit, MAX_TOOL_NAME_LENGTH - name.length),
			MAX_TOOL_PREFIX_LENGTH
		);
		const usedPrefixes = new SvelteSet(otherToolPrefixes);
		for (let index = 1; ; index += 1) {
			const suffix = index === 1 ? '_' : `_${index}_`;
			if (suffix.length >= maxPrefixLength) return '';
			const prefix = stem.slice(0, maxPrefixLength - suffix.length) + suffix;
			if (!usedPrefixes.has(prefix) && !names.some((name) => siblingNames.has(prefix + name))) {
				return prefix;
			}
		}
	}

	function editConfiguration() {
		if (!configuringEntry) return;
		dialog = 'configure';
	}

	function canRevealComponentConfiguration() {
		const vmcp = modifyingVMcp;
		return Boolean(vmcp && (profile.current.isAdmin?.() || profile.current.id === vmcp.userID));
	}

	function editDetails() {
		if (!configuringComponent || !modifyingVMcp) return;
		dialog = 'details';
	}

	function editOAuth() {
		if (!canSeeComponentOAuth()) return;
		dialog = 'oauth';
	}

	// A read-only view also lists catalog values that are set but hidden, so it is shown for a
	// component that has only those.
	function canSeeComponentConfiguration(readonly: boolean) {
		if (!modifyingVMcp || !configuringEntry) return false;
		if (!(profile.current.hasAdminAccess?.() || canRevealComponentConfiguration())) return false;
		return (
			hasVMcpComponentConfiguration(configuringEntry) ||
			(readonly && catalogConfigurationFields(configuringEntry).some(hasSensitiveCatalogValue))
		);
	}

	// Preconfigured OAuth belongs to a remote component of a shared vMCP. Administrators, read-only
	// administrators and auditors see it; only administrators change it, which VMcpComponentOAuth
	// decides. It is kept outside the manifest, so it stays available on a catalog-synced vMCP.
	function canSeeComponentOAuth() {
		return Boolean(
			modifyingVMcp?.id &&
			!modifyingVMcp.userID &&
			configuringComponent?.catalogEntry?.manifest?.runtime === 'remote' &&
			profile.current.hasAdminAccess?.()
		);
	}

	function returnToActions() {
		if (postCreateConfiguration) {
			close();
			return;
		}
		if (configuringComponent && modifyingVMcp) {
			dialog = 'actions';
			return;
		}
		close();
	}

	async function saveConfiguration(
		configuration: VMCPConfigurationPolicy[],
		forceSingleUser: boolean
	) {
		const component = configuringComponent;
		if (!component) {
			close();
			return;
		}
		const vmcpId = modifyingVMcp?.id;
		if (!vmcpId) {
			close();
			return;
		}

		try {
			const latest = await UserService.getVMCP(vmcpId);
			const id = vmcpComponentId(component);
			const components = latest.components ?? [];
			const index = components.findIndex((candidate) => vmcpComponentId(candidate) === id);
			if (index < 0) {
				close();
				return;
			}
			const nextComponents = components.map((candidate, componentIndex) =>
				componentIndex === index
					? {
							...candidate,
							...component,
							configuration,
							forceSingleUser,
							id: candidate.id ?? component.id
						}
					: candidate
			);
			const updated = await UserService.updateVMCP(latest.id, {
				...vmcpManifest(latest),
				components: nextComponents
			});
			modifyingVMcp = updated;
			notifications.add(
				m.vmcps_configuration_updated_for({
					server: component.catalogEntry?.manifest?.name ?? component.name ?? m.vmcps_this_server(),
					vmcp: updated.displayName
				}),
				'success'
			);
			onVMcpChanged?.(updated);
			if (postCreateConfiguration) {
				const entry = configuringEntry;
				const saved = findComponent(updated, vmcpComponentId(component));
				postCreateConfiguration = false;
				if (saved) {
					offerToolsAfterCreate(updated, saved, entry);
					return;
				}
				close();
				return;
			}
			close();
		} catch {
			notifications.add(m.vmcps_failed_to_update_vmcp_configuration());
			throw new Error(m.vmcps_failed_to_update_vmcp_configuration());
		}
	}

	async function saveDetails(details: { name: string; toolPrefix: string }) {
		const component = configuringComponent;
		if (!component) {
			close();
			return;
		}
		const vmcpId = modifyingVMcp?.id;
		if (!vmcpId) {
			close();
			return;
		}

		try {
			const latest = await UserService.getVMCP(vmcpId);
			const id = vmcpComponentId(component);
			const index = (latest.components ?? []).findIndex(
				(candidate) => vmcpComponentId(candidate) === id
			);
			if (index < 0) {
				close();
				return;
			}
			const trimmedName = details.name.trim();
			const trimmedPrefix = details.toolPrefix.trim();
			latest.components[index] = {
				...latest.components[index],
				name: trimmedName,
				toolPrefix: trimmedPrefix,
				id: latest.components[index].id ?? component.id
			};
			const updated = await UserService.updateVMCP(latest.id, {
				...vmcpManifest(latest),
				components: latest.components
			});
			modifyingVMcp = updated;
			notifications.add(
				m.vmcps_details_updated_for({
					server: trimmedName || component.name,
					vmcp: updated.displayName
				}),
				'success'
			);
			onVMcpChanged?.(updated);
			close();
		} catch {
			notifications.add(m.vmcps_failed_to_update_details());
			throw new Error(m.vmcps_failed_to_update_details());
		}
	}

	function modifyToolsFromActions(readonly = false) {
		const vmcp = modifyingVMcp;
		const component = configuringComponent;
		if (!vmcp || !component) return;
		if (readonly || component.toolOverrides?.length) {
			openEdit(vmcp, component);
			return;
		}
		openSetup(vmcp, component, true);
	}

	function refreshTools(
		component?: VMCPComponent,
		vmcp?: VMCP,
		onCollected?: (config: VMCPComponent) => void
	) {
		if (vmcp && onCollected && component?.catalogEntry) {
			if (!configure(vmcp, component, true, true)) return;
			collecting = true;
			collectTools = onCollected;
			dialog = 'setup';
			return;
		}
		const currentVMcp = modifyingVMcp;
		const currentComponent = configuringComponent;
		if (currentVMcp && currentComponent) openSetup(currentVMcp, currentComponent, true, true);
	}

	async function saveEditedTools() {
		const component = configuringComponent;
		if (!component) {
			close();
			return false;
		}
		return saveTools({
			...component,
			toolPrefix,
			toolOverrides: toolOverridesFromRows(tools)
		});
	}

	function offerToolSearchRecommendation(vmcp: VMCP) {
		if (vmcp.toolSearch || recommendedVMcpIDs.has(vmcp.id)) return;
		// Recommendations use available counts without triggering tool discovery.
		const counts = getToolCounts(resolveVMcpComponents(vmcp));
		if (counts.enabled <= 50) return;
		recommendedVMcpIDs.add(vmcp.id);
		toolSearchError = undefined;
		pendingToolSearchRecommendation = { vmcp, approximate: counts.approximate };
	}

	function dismissToolSearchRecommendation() {
		if (enablingToolSearch) return;
		pendingToolSearchRecommendation = undefined;
		toolSearchError = undefined;
	}

	async function enableToolSearch() {
		const pending = pendingToolSearchRecommendation;
		if (!pending || enablingToolSearch) return;
		enablingToolSearch = true;
		toolSearchError = undefined;
		try {
			// Re-read so enabling search preserves tool selections and other edits
			// made since the recommendation appeared.
			const latest = await UserService.getVMCP(pending.vmcp.id);
			const updated = latest.toolSearch
				? latest
				: await UserService.updateVMCP(latest.id, {
						...vmcpManifest(latest),
						toolSearch: true
					});
			onVMcpChanged?.(updated);
			pendingToolSearchRecommendation = undefined;
		} catch {
			toolSearchError = m.vmcps_failed_to_update();
		} finally {
			enablingToolSearch = false;
		}
	}

	async function saveTools(componentConfig: VMCPComponent) {
		if (collectTools) {
			const done = collectTools;
			collectTools = undefined;
			done(componentConfig);
			close();
			return false;
		}

		const vmcpId = modifyingVMcp?.id;
		if (!vmcpId) {
			close();
			return false;
		}

		try {
			const latest = await UserService.getVMCP(vmcpId);
			const id = vmcpComponentId(componentConfig);
			const components = latest.components ?? [];
			const index = components.findIndex((candidate) => vmcpComponentId(candidate) === id);
			if (index < 0) {
				close();
				return false;
			}
			const toolOverrides = componentConfig.toolOverrides?.filter((tool) => !tool.removed);
			const nextComponents = components.map((component, componentIndex) =>
				componentIndex === index
					? {
							...component,
							...componentConfig,
							toolOverrides,
							id: component.id ?? componentConfig.id
						}
					: component
			);
			const updated = await UserService.updateVMCP(latest.id, {
				...vmcpManifest(latest),
				components: nextComponents
			});
			modifyingVMcp = updated;
			notifications.add(
				m.vmcps_tools_updated_for({
					server:
						componentConfig.catalogEntry?.manifest?.name ??
						componentConfig.name ??
						m.vmcps_this_server(),
					vmcp: updated.displayName
				}),
				'success'
			);
			onVMcpChanged?.(updated);
			offerToolSearchRecommendation(updated);
			return true;
		} catch {
			notifications.add(m.vmcps_failed_to_update_tools());
			return false;
		} finally {
			close();
		}
	}

	function promptRemove() {
		if (!modifyingVMcp || !configuringComponent || !configuringEntry) return;
		if ((modifyingVMcp.components ?? []).length <= 1) return;
		pendingRemoval = {
			component: {
				id: configuringComponentId,
				name: configuringComponent.name || configuringEntry.manifest.name,
				description:
					configuringEntry.manifest.shortDescription || configuringEntry.manifest.description,
				icon: configuringEntry.manifest.icon
			},
			vmcp: modifyingVMcp
		};
		dialog = undefined;
	}

	function cancelRemove() {
		pendingRemoval = undefined;
		close();
	}

	async function removeComponent() {
		if (!pendingRemoval) return;
		const { component, vmcp } = pendingRemoval;
		const lastComponentWarning = m.vmcps_cannot_remove_last_component();
		if ((vmcp.components ?? []).length <= 1) {
			notifications.add(lastComponentWarning);
			pendingRemoval = undefined;
			return;
		}

		removing = true;
		try {
			const latest = await UserService.getVMCP(vmcp.id);
			if ((latest.components ?? []).length <= 1) {
				notifications.add(lastComponentWarning);
				return;
			}
			const updated = await UserService.updateVMCP(latest.id, {
				...vmcpManifest(latest),
				components: (latest.components ?? []).filter(
					(candidate) =>
						vmcpComponentId(candidate) !== component.id &&
						candidate.mcpServerCatalogEntryID !== component.id
				)
			});
			notifications.add(
				m.vmcps_server_removed_from({ server: component.name ?? '', vmcp: updated.displayName }),
				'success'
			);
			onVMcpChanged?.(updated);
		} catch {
			notifications.add(m.vmcps_failed_to_remove_server());
		} finally {
			removing = false;
			pendingRemoval = undefined;
			close();
		}
	}

	return {
		get pendingToolSearchRecommendation() {
			return pendingToolSearchRecommendation;
		},
		get enablingToolSearch() {
			return enablingToolSearch;
		},
		get toolSearchError() {
			return toolSearchError;
		},
		get dialog() {
			return dialog;
		},
		get addedServer() {
			return addedServer;
		},
		get pendingRemoval() {
			return pendingRemoval;
		},
		get removing() {
			return removing;
		},
		get modifyingVMcp() {
			return modifyingVMcp;
		},
		get configuringEntry() {
			return configuringEntry;
		},
		get configuringComponentId() {
			return configuringComponentId;
		},
		get configuringComponent() {
			return configuringComponent;
		},
		get tools() {
			return tools;
		},
		get toolPrefix() {
			return toolPrefix;
		},
		get modifyingExistingComponent() {
			return modifyingExistingComponent;
		},
		get refresh() {
			return refreshToolsRequested;
		},
		get collecting() {
			return collecting;
		},
		get existingToolPrefix() {
			return existingToolPrefix;
		},
		get otherEffectiveNames() {
			return otherEffectiveNames;
		},
		get otherToolPrefixes() {
			return otherToolPrefixes;
		},
		get excludedComponentIds() {
			return excludedComponentIds;
		},
		canSeeComponentConfiguration,
		get canSeeComponentOAuth() {
			return canSeeComponentOAuth();
		},
		canRevealComponentConfiguration,
		get postCreateConfiguration() {
			return postCreateConfiguration;
		},
		setOnVMcpChanged(handler: ((vmcp: VMCP) => void) | undefined) {
			onVMcpChanged = handler;
		},
		close,
		collectComponentTools,
		openSetup,
		openEdit,
		openComponent,
		editComponent,
		promptRemoveComponent,
		offerToolSelection,
		suggestToolPrefix,
		handleVMcpCreated,
		selectToolsForAdded,
		editConfiguration,
		editDetails,
		editOAuth,
		returnToActions,
		saveConfiguration,
		saveDetails,
		modifyToolsFromActions,
		refreshTools,
		saveEditedTools,
		saveTools,
		dismissToolSearchRecommendation,
		enableToolSearch,
		promptRemove,
		cancelRemove,
		removeComponent
	};
}

export type VMcpToolFlow = ReturnType<typeof createVMcpToolFlow>;
