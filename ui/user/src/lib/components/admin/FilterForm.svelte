<script lang="ts">
	import { beforeNavigate } from '$app/navigation';
	import { MCP_FILTERS_FIELD_IDS } from '$lib/constants';
	import { HttpError } from '$lib/errors';
	import type { FormValidation } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import {
		AdminService,
		type MCPFilter,
		type MCPFilterInput,
		type MCPFilterManifest,
		type Runtime,
		type RuntimeFormData
	} from '$lib/services';
	import { EventStreamService } from '$lib/services/admin/eventstream.svelte';
	import { getManifestConfiguration } from '$lib/services/user/mcp';
	import {
		convertServerRuntimeFormDataToManifest,
		validateRuntimeForm
	} from '$lib/services/user/mcp';
	import { version } from '$lib/stores';
	import PageLoading from '../PageLoading.svelte';
	import Select from '../Select.svelte';
	import Form from '../form/Form.svelte';
	import { defineForm, fieldComponent, group, slot, stringField } from '../form/defineForm';
	import FilterRuntimeSection from './FilterRuntimeSection.svelte';
	import SelectorsAndResourcesFormSegment from './SelectorsAndResourcesFormSegment.svelte';
	import {
		credentialEnvironment,
		credentialKeys,
		credentialMutationRequired,
		readCredentialPolicy,
		validateCredentialPolicy
	} from './credentialPolicy';
	import {
		setFilterFormContext,
		type FilterDraft,
		type FilterRuntimeFormData
	} from './filterFormContext';
	import { onMount, untrack } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		filter?: MCPFilterInput;
		onCreate?: (filter?: MCPFilter) => void;
		onUpdate?: (filter?: MCPFilter) => void;
		onCancel?: () => void;
		readonly?: boolean;
		mcpSystemCatalogEntryId?: string;
	}

	let {
		filter: initialFilter,
		onCreate,
		onUpdate,
		onCancel,
		readonly,
		mcpSystemCatalogEntryId
	}: Props = $props();

	let initialFilterId = $derived(initialFilter?.id);

	function toFilterFormState(source?: MCPFilterInput, current?: FilterDraft): FilterDraft {
		return {
			name: source?.name ?? current?.name ?? '',
			resources:
				source?.resources?.map((resource) => ({ ...resource })) ?? current?.resources ?? [],
			url: source?.url ?? current?.url ?? '',
			secret: source?.secret || current?.secret || '',
			selectors:
				source?.selectors?.map((selector) => ({
					...selector,
					identifiers: selector.identifiers ? [...selector.identifiers] : undefined
				})) ??
				current?.selectors ??
				[],
			toolName: source?.toolName ?? current?.toolName ?? '',
			allowedToMutate: source?.allowedToMutate ?? current?.allowedToMutate ?? false,
			disabled: !!source?.disabled
		};
	}

	let filter = $state<FilterDraft>(
		untrack(() =>
			initialFilter
				? toFilterFormState(initialFilter)
				: {
						name: '',
						resources: [{ id: 'default', type: 'mcpCatalog' }],
						url: '',
						secret: '',
						selectors: [],
						toolName: '',
						allowedToMutate: false,
						disabled: false
					}
		)
	);

	let runtimeFormData = $state<FilterRuntimeFormData | undefined>(
		untrack(() => convertToRuntimeFormData(initialFilter))
	);
	let credentialConfigurationLoaded = $state(untrack(() => !initialFilter?.id));
	let credentialLoadError = $state('');
	let disableError = $state('');
	let isCredentialFilter = $derived(
		filter.toolName === 'filter_credentials' && !!mcpSystemCatalogEntryId
	);
	let credentialPolicy = $derived(readCredentialPolicy(runtimeFormData?.env ?? []));
	let credentialError = $derived(
		isCredentialFilter ? validateCredentialPolicy(credentialPolicy) : undefined
	);
	let runtimeTypeSelect = $derived(runtimeFormData ? runtimeFormData.runtime : 'webhook-url');
	const allRuntimeOptions = [
		{ id: 'webhook-url', label: m.mcps_filters_webhook_url() },
		{ id: 'remote', label: m.mcps_catalog_runtime_remote() },
		{ id: 'npx', label: 'NPX' },
		{ id: 'uvx', label: 'UVX' },
		{ id: 'containerized', label: m.mcps_catalog_runtime_containerized() }
	];
	// The "none" runtime backend runs no workloads, so only a remote MCP server can back a filter. A new filter starts
	// as remote, and an existing filter keeps its own type listed so that the form still shows it.
	const remoteOnly = version.current.engine === 'none';
	if (remoteOnly && !untrack(() => initialFilter?.id || runtimeFormData)) {
		handleRuntimeChange({ id: 'remote', label: '' });
	}
	const runtimeOptions = remoteOnly
		? allRuntimeOptions.filter(
				(option) => option.id === 'remote' || option.id === untrack(() => runtimeTypeSelect)
			)
		: allRuntimeOptions;

	let saving = $state<boolean | undefined>();
	let removingSecret = $state(false);
	const isPrebuiltEntry = $derived(!!mcpSystemCatalogEntryId);

	let launchFilterData = $state<MCPFilter>();
	let launchError = $state<string>();
	let launchProgress = $state<number>(0);
	let launchLogsEventStream = $state<EventStreamService<string>>();
	let launchLogs = $state<string[]>([]);

	const UNSAVED_LAUNCH_EXIT_MESSAGE = m.mcps_filters_unsaved_exit();

	beforeNavigate(({ cancel }) => {
		if (!launchFilterData) return;
		if (!confirm(UNSAVED_LAUNCH_EXIT_MESSAGE)) {
			cancel();
			return;
		}
		if (!initialFilterId && launchFilterData.id) {
			void AdminService.deleteMCPFilter(launchFilterData.id).catch(() => {});
		}
	});

	onMount(() => {
		if (initialFilterId) {
			void revealServerValues();
		}

		function handleBeforeUnload(e: BeforeUnloadEvent) {
			if (!launchFilterData) return;
			e.preventDefault();
			e.returnValue = UNSAVED_LAUNCH_EXIT_MESSAGE;
		}

		function handlePageHide(e: PageTransitionEvent) {
			if (e.persisted) return;
			if (initialFilterId) return;
			const id = launchFilterData?.id;
			if (!id) return;
			void AdminService.deleteMCPFilter(id, { keepalive: true }).catch(() => {});
		}

		window.addEventListener('beforeunload', handleBeforeUnload);
		window.addEventListener('pagehide', handlePageHide);

		return () => {
			window.removeEventListener('beforeunload', handleBeforeUnload);
			window.removeEventListener('pagehide', handlePageHide);
		};
	});

	async function revealServerValues() {
		if (!initialFilterId || readonly) return;
		try {
			const response = await AdminService.revealMCPFilter(initialFilterId);

			// Update environment variables with revealed values
			if (runtimeFormData?.env) {
				runtimeFormData.env = runtimeFormData.env.map((env) => ({
					...env,
					value: response[env.key] ?? ''
				}));
			}

			if (isCredentialFilter && runtimeFormData) {
				// Saved values can outlive fields in the instance's old manifest.
				// Preserve them, including unsupported IDs, for validation and repair.
				for (const key of credentialKeys) {
					if (!runtimeFormData.env.some((field) => field.key === key)) {
						runtimeFormData.env.push({
							key,
							name: key,
							description: '',
							required: false,
							sensitive: false,
							value: response[key] ?? ''
						});
					}
				}
			}
			credentialConfigurationLoaded = true;

			// Update headers in the appropriate runtime config based on runtime type
			if (runtimeFormData?.runtime === 'remote') {
				if (runtimeFormData.remoteConfig?.headers) {
					runtimeFormData.remoteConfig.headers = runtimeFormData.remoteConfig.headers.map(
						(header) => ({
							...header,
							value: response[header.key] ?? ''
						})
					);
				}
				if (runtimeFormData.remoteServerConfig?.headers) {
					runtimeFormData.remoteServerConfig.headers =
						runtimeFormData.remoteServerConfig.headers.map((header) => ({
							...header,
							value: response[header.key] ?? ''
						}));
				}
			}
		} catch (error) {
			if (error instanceof HttpError && error.statusCode === 404) {
				// 404 means no credentials were set.
				credentialConfigurationLoaded = true;
				return;
			}
			if (isCredentialFilter) {
				credentialLoadError =
					'Unable to load the saved credential policy. Reload this page before editing.';
				return;
			}
			throw error;
		}
	}

	function convertToRuntimeFormData(filter?: MCPFilterInput): FilterRuntimeFormData | undefined {
		if (!filter || !filter.mcpServerManifest) {
			return undefined;
		} else {
			const manifest = filter.mcpServerManifest;
			const formData: FilterRuntimeFormData = {
				categories: manifest.metadata?.categories?.split(',').filter((c) => c.trim()) ?? [''],
				icon: manifest.icon ?? '',
				name: manifest.name ?? '',
				description: manifest.description ?? '',
				env: getManifestConfiguration(manifest).env?.map((env) => ({ ...env, value: '' })) ?? [],
				runtime: manifest.runtime ?? 'npx',
				npxConfig: undefined,
				uvxConfig: undefined,
				containerizedConfig: undefined,
				remoteConfig: undefined,
				remoteServerConfig: undefined
			};

			// Initialize the appropriate runtime config based on the runtime type
			switch (manifest.runtime) {
				case 'npx':
					formData.npxConfig = manifest.npxConfig || { package: '', args: [] };
					break;
				case 'uvx':
					formData.uvxConfig = manifest.uvxConfig || { package: '', command: '', args: [] };
					break;
				case 'containerized':
					formData.containerizedConfig = manifest.containerizedConfig || {
						image: '',
						port: 0,
						path: '',
						command: '',
						args: []
					};
					break;
				case 'remote':
					formData.remoteServerConfig = manifest.remoteConfig
						? {
								url: manifest.remoteConfig.url ?? '',
								localhostCallbackEnabled: manifest.remoteConfig.localhostCallbackEnabled,
								localhostCallbackPath: manifest.remoteConfig.localhostCallbackPath,
								headers:
									getManifestConfiguration(manifest).headers.map((h) => ({ ...h, value: '' })) ?? []
							}
						: { url: '', headers: [] };
					break;
			}

			return formData;
		}
	}

	async function handleRemoveSecret() {
		if (!initialFilterId) return;

		removingSecret = true;
		try {
			await AdminService.deconfigureMCPFilter(initialFilterId);
			// Clear the secret field and update the filter state
			filter.secret = '';
			// Update the initial filter to reflect that it no longer has a secret
			if (initialFilter) {
				initialFilter.hasSecret = false;
			}
		} finally {
			removingSecret = false;
		}
	}

	function handleRuntimeChange(option: { id: string; label: string }) {
		if (option.id === 'webhook-url') {
			runtimeFormData = undefined;
			return;
		}

		// reset webhook url fields
		filter.url = '';
		filter.secret = '';

		const newRuntime = option.id as Runtime;
		if (!runtimeFormData) {
			runtimeFormData = {
				categories: [''],
				name: '',
				description: '',
				env: [],
				icon: '',
				runtime: 'npx' as Runtime,
				npxConfig: { package: '', args: [] },
				uvxConfig: undefined,
				containerizedConfig: undefined,
				remoteConfig: undefined,
				remoteServerConfig: undefined
			};
		}
		runtimeFormData.runtime = newRuntime;

		// Clear all runtime configs first
		runtimeFormData.npxConfig = undefined;
		runtimeFormData.uvxConfig = undefined;
		runtimeFormData.containerizedConfig = undefined;
		runtimeFormData.remoteConfig = undefined;
		runtimeFormData.remoteServerConfig = undefined;

		// Initialize the appropriate config based on the new runtime
		switch (newRuntime) {
			case 'npx':
				runtimeFormData.npxConfig = { package: '', args: [] };
				break;
			case 'uvx':
				runtimeFormData.uvxConfig = { package: '', command: '', args: [] };
				break;
			case 'containerized':
				runtimeFormData.containerizedConfig = {
					image: '',
					port: 0,
					path: '',
					command: '',
					args: []
				};
				break;
			case 'remote':
				runtimeFormData.remoteServerConfig = { url: '', headers: [] };
				break;
		}
	}

	function handleCancel() {
		if (onCancel) {
			onCancel();
			return;
		}
		if (initialFilterId) {
			onUpdate?.(undefined);
		} else {
			onCreate?.(undefined);
		}
	}

	function listLaunchLogs(filterId: string) {
		launchLogsEventStream = new EventStreamService<string>();

		launchLogsEventStream.connect(`/api/mcp-webhook-validations/${filterId}/logs`, {
			onMessage: (data) => {
				launchLogs = [...launchLogs, data];
			}
		});
	}

	async function handleCloseLaunch() {
		if (launchLogsEventStream) {
			launchLogsEventStream.disconnect();
		}

		if (!initialFilter && launchFilterData) {
			// delete the filter
			await AdminService.deleteMCPFilter(launchFilterData.id);
		}

		launchError = undefined;
		launchFilterData = undefined;
		saving = false;
	}

	async function validateLaunch(
		filterData: MCPFilter,
		mcpServerManifest: ReturnType<typeof convertServerRuntimeFormDataToManifest> | undefined
	) {
		if (mcpServerManifest) {
			const configValues = isCredentialFilter
				? {
						...Object.fromEntries(
							(runtimeFormData?.env ?? []).map((field) => [field.key, field.value ?? ''])
						),
						...credentialEnvironment(credentialPolicy)
					}
				: Object.fromEntries(
						(mcpServerManifest.manifest.config ?? [])
							.filter((field) => !field.userAllowed && field.key && field.value)
							.map((field) => [field.key, field.value])
					);

			// Configure the server with the collected values if any exist
			if (Object.keys(configValues).length > 0) {
				await AdminService.configureMCPFilter(filterData.id, configValues);
			}
		}

		const launchResponse = filterData.disabled
			? { success: true }
			: await AdminService.launchMCPFilter(filterData.id);

		if (!launchResponse.success) {
			launchError = launchResponse.message;
			launchFilterData = filterData;
			listLaunchLogs(filterData.id);
			return false;
		}

		launchProgress = 100;
		await new Promise((resolve) => setTimeout(resolve, 500));
		return true;
	}

	async function disableCredentialFilter() {
		if (!initialFilterId || !initialFilter || readonly) return;
		saving = true;
		disableError = '';
		try {
			// Use saved settings so disabling never applies unsaved policy changes.
			const result = await AdminService.updateMCPFilter(initialFilterId, {
				name: initialFilter.name,
				resources: initialFilter.resources,
				url: initialFilter.url,
				selectors: initialFilter.selectors,
				toolName: initialFilter.toolName,
				allowedToMutate: initialFilter.allowedToMutate,
				systemMCPServerCatalogEntryID: mcpSystemCatalogEntryId,
				disabled: true
			});
			filter = toFilterFormState(result, filter);
			onUpdate?.(result);
		} catch (err) {
			disableError = err instanceof Error ? err.message : 'Unable to disable filter';
		} finally {
			saving = false;
		}
	}

	async function handleSave() {
		// The saved credential policy is still loading; saving now would overwrite it.
		if (isCredentialFilter && !credentialConfigurationLoaded) return;

		saving = true;

		if (launchLogsEventStream) {
			// reset launch logs
			launchLogsEventStream.disconnect();
			launchLogsEventStream = undefined;
			launchLogs = [];
		}

		launchError = undefined;
		launchFilterData = undefined;
		launchProgress = 0;

		let timeout1 = setTimeout(() => {
			launchProgress = 10;
		}, 100);

		let timeout2 = setTimeout(() => {
			launchProgress = 30;
		}, 3000);

		let timeout3 = setTimeout(() => {
			launchProgress = 80;
		}, 10000);

		try {
			const mcpServerManifest = runtimeFormData
				? convertServerRuntimeFormDataToManifest(runtimeFormData as RuntimeFormData)
				: undefined;
			const selectors =
				filter.selectors.length > 0
					? filter.selectors
							.map((s) => ({
								...s,
								identifiers: s.identifiers?.filter((id) => id.trim()) || []
							}))
							.filter((s) => s.method || (s.identifiers && s.identifiers.length > 0))
					: undefined;

			const manifest: MCPFilterManifest = {
				name: filter.name,
				resources: filter.resources,
				url: filter.url,
				secret: filter.secret || undefined,
				selectors,
				toolName: filter.toolName,
				allowedToMutate:
					!!filter.allowedToMutate ||
					(isCredentialFilter && credentialMutationRequired(credentialPolicy)),
				disabled: filter.disabled ?? false,
				...(isPrebuiltEntry
					? {
							systemMCPServerCatalogEntryID: mcpSystemCatalogEntryId
						}
					: {
							mcpServerManifest: mcpServerManifest?.manifest
						})
			};

			if (initialFilterId) {
				const result = await AdminService.updateMCPFilter(initialFilterId, manifest);
				// skip launch for disabled mcp filter
				const launchSuccess = await validateLaunch(result, mcpServerManifest);

				if (launchSuccess) {
					filter = toFilterFormState(result, filter);
					saving = false;
					onUpdate?.(result);
				}
			} else {
				const result = await AdminService.createMCPFilter(manifest);
				const launchSuccess = await validateLaunch(result, mcpServerManifest);
				if (launchSuccess) {
					saving = false;
					onCreate?.(result);
				}
			}
		} catch (err) {
			launchError = err instanceof Error ? err.message : m.mcps_unknown_error();
		} finally {
			clearTimeout(timeout1);
			clearTimeout(timeout2);
			clearTimeout(timeout3);
		}
	}

	function sectionErrors(data: FilterDraft): Record<string, string | true> {
		const errors: Record<string, string | true> = {};
		if (!runtimeFormData && !data.url.trim()) {
			errors.url = m.core_value_required({ field: m.mcps_filters_webhook_url() });
		}
		if (runtimeFormData && !data.toolName?.trim()) {
			errors.toolName = m.mcps_filters_tool_name_required();
		}
		if (runtimeFormData && !isPrebuiltEntry) {
			const { required, invalid } = validateRuntimeForm(
				runtimeFormData as RuntimeFormData,
				'filter',
				true
			);
			for (const key of Object.keys(required)) errors[`runtime.required.${key}`] = true;
			for (const key of Object.keys(invalid)) errors[`runtime.invalid.${key}`] = true;
		}
		if (isCredentialFilter && (credentialLoadError || credentialError)) {
			errors.credential = credentialLoadError || credentialError || true;
		}
		return errors;
	}

	async function saveFromToggle(validation: FormValidation<string>) {
		if (isCredentialFilter && !filter.disabled) {
			await disableCredentialFilter();
			return;
		}
		filter.disabled = !filter.disabled;
		if (isCredentialFilter && !credentialConfigurationLoaded) return;
		if (!(await validation.check())) {
			filter.disabled = !filter.disabled;
			return;
		}
		await handleSave();
	}

	setFilterFormContext({
		get runtime() {
			return runtimeFormData;
		},
		get isPrebuiltEntry() {
			return isPrebuiltEntry;
		},
		get isCredentialFilter() {
			return isCredentialFilter;
		},
		get credentialLoadError() {
			return credentialLoadError;
		},
		get credentialConfigurationLoaded() {
			return credentialConfigurationLoaded;
		},
		get initialFilter() {
			return initialFilter;
		},
		get removingSecret() {
			return removingSecret;
		},
		get saving() {
			return saving;
		},
		handleRemoveSecret
	});

	const layout = defineForm<FilterDraft>([
		group({
			id: MCP_FILTERS_FIELD_IDS.basicDetails,
			children: [
				stringField('name', {
					label: () => m.core_name(),
					required: true,
					domId: 'filter-name'
				}),
				slot({ id: 'type', when: () => !mcpSystemCatalogEntryId })
			]
		}),
		stringField('url', { component: fieldComponent(FilterRuntimeSection) }),
		slot({ id: 'divider' }),
		slot({ id: 'selectors' })
	]);
</script>

<Form
	data={filter}
	{layout}
	{readonly}
	validate={sectionErrors}
	submitAction="save"
	checkOnSubmit={() => !(isCredentialFilter && !credentialConfigurationLoaded)}
	onSave={handleSave}
	animate={!initialFilterId}
	onCancel={handleCancel}
	saveLabel={m.core_save()}
	saveId={MCP_FILTERS_FIELD_IDS.saveBtn}
	busy={saving}
	saveDisabled={isCredentialFilter && !credentialConfigurationLoaded}
>
	{#snippet slot(id)}
		{#if id === 'type'}
			<div class="flex flex-col gap-2">
				<label for={MCP_FILTERS_FIELD_IDS.runtimeSelector} class="text-sm font-light"
					>{m.core_type()}</label
				>
				<div class="w-full">
					<Select
						id={MCP_FILTERS_FIELD_IDS.runtimeSelector}
						options={runtimeOptions}
						bind:selected={runtimeTypeSelect}
						onSelect={handleRuntimeChange}
						disabled={readonly || isPrebuiltEntry}
					/>
				</div>
			</div>
		{:else if id === 'divider'}
			<div class="bg-base-400 my-4 h-px w-full"></div>
		{:else if id === 'selectors'}
			<SelectorsAndResourcesFormSegment bind:form={filter} {readonly} />
		{/if}
	{/snippet}
	{#snippet footerNotice()}
		{#if disableError}<p role="alert" class="text-error">{disableError}</p>{/if}
	{/snippet}
	{#snippet actions(validation)}
		{#if initialFilter?.id}
			<button
				type="button"
				class={twMerge('btn btn-soft text-sm', filter.disabled ? 'btn-primary' : 'btn-error')}
				disabled={saving ||
					(isCredentialFilter &&
						filter.disabled &&
						(!credentialConfigurationLoaded || !!credentialLoadError || !!credentialError))}
				onclick={() => saveFromToggle(validation)}
			>
				{#if saving}
					<Loading class="size-4" />
				{:else}
					{filter.disabled ? m.mcps_filters_enable() : m.mcps_filters_disable()}
				{/if}
			</button>
		{/if}
	{/snippet}
</Form>

<PageLoading
	isProgressBar
	show={!!saving}
	text={m.mcps_filters_configuring()}
	progress={launchProgress}
	error={launchError}
	errorClasses={{
		root: 'md:w-[95vw]'
	}}
	onClose={handleCloseLaunch}
>
	{#snippet errorPreContent()}
		<h4 class="text-xl font-semibold">{m.mcps_filters_launch_failed_form_filter()}</h4>
	{/snippet}

	{#snippet errorPostContent()}
		{#if launchLogs.length > 0}
			<div
				class="default-scrollbar-thin bg-base-200 max-h-[50vh] w-full overflow-y-auto rounded-lg p-4 shadow-inner"
			>
				{#each launchLogs as log, i (i)}
					<div class="font-mono text-sm">
						<span class="text-muted-content">{log}</span>
					</div>
				{/each}
			</div>
		{:else}
			<p class="text-md self-start">{m.mcps_filters_launch_issue_form_filter()}</p>
		{/if}

		<div class="flex w-full flex-col items-center gap-2 md:flex-row">
			<button
				type="button"
				class="btn btn-secondary w-full md:w-1/2 md:flex-1"
				onclick={handleCloseLaunch}>{m.core_close()}</button
			>
		</div>
	{/snippet}
</PageLoading>
