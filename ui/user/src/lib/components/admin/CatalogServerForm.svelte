<script lang="ts">
	import { CATALOG_SERVER_FIELD_IDS } from '$lib/constants';
	import { HttpError } from '$lib/errors';
	import { highlightFirstAvailableField } from '$lib/form';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import {
		AdminService,
		UserService,
		type MCPCatalogServer,
		type LaunchServerType,
		type MCPCatalogEntry,
		type MCPResourceRequirements,
		type MCPAllowedSecretBindingTarget,
		type MCPTunnel,
		type RuntimeFormData,
		type MCPCatalogEntryServerManifest,
		type Runtime,
		Group
	} from '$lib/services';
	import type { OpenAPIRuntimeConfig } from '$lib/services';
	import type {
		OpenAPIDestinationValidation,
		OpenAPIImportDraft,
		OpenAPIImportResult,
		OpenAPIMetadata
	} from '$lib/services/openapi';
	import { normalizeOpenAPIConfig, validateOpenAPIDestination } from '$lib/services/openapi';
	import { MAX_CATALOG_ENTRY_SHORT_DESCRIPTION_LENGTH } from '$lib/services/user/constants';
	import { getManifestConfiguration } from '$lib/services/user/mcp';
	import {
		convertCategoriesToMetadata,
		convertServerRuntimeFormDataToManifest,
		hasSecretBinding,
		isKubernetesRuntimeBackend,
		sanitizeEgressDomains,
		supportsObotHeaders,
		sanitizeResourceRuntimeConfig,
		validateRuntimeForm
	} from '$lib/services/user/mcp';
	import { notifications, profile, version } from '$lib/stores';
	import MarkdownInput from '../MarkdownInput.svelte';
	import CatalogConfigurationForm from '../mcp/CatalogConfigurationForm.svelte';
	import ContainerizedRuntimeForm from '../mcp/ContainerizedRuntimeForm.svelte';
	import CustomConfigurationForm from '../mcp/CustomConfigurationForm.svelte';
	import MultiUserHeadersForm from '../mcp/MultiUserHeadersForm.svelte';
	import NpxRuntimeForm from '../mcp/NpxRuntimeForm.svelte';
	import OpenAPIConfiguration from '../mcp/OpenAPIConfiguration.svelte';
	import RemoteRuntimeForm from '../mcp/RemoteRuntimeForm.svelte';
	import ResourceRuntimeForm from '../mcp/ResourceRuntimeForm.svelte';
	import RuntimeSelector from '../mcp/RuntimeSelector.svelte';
	import UvxRuntimeForm from '../mcp/UvxRuntimeForm.svelte';
	import SelectMcpAccessControlRules from './SelectMcpAccessControlRules.svelte';
	import { Info } from '@lucide/svelte';
	import { onDestroy, onMount, untrack, type Snippet } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		id?: string;
		entity?: 'workspace' | 'catalog';
		entry?: MCPCatalogEntry | MCPCatalogServer;
		type?: LaunchServerType;
		initialOpenAPIImport?: OpenAPIImportDraft;
		readonly?: boolean;
		onCancel?: () => void;
		onSubmit?: (data: MCPCatalogEntry | MCPCatalogServer, message?: string) => void;
		hideTitle?: boolean;
		readonlyMessage?: Snippet;
		onConfigureOAuth?: () => void;
		canConfigureOAuthCredentials?: boolean;
	}

	let {
		id,
		entity = 'catalog',
		entry,
		readonly,
		type: newType = 'hosted',
		initialOpenAPIImport,
		onCancel,
		onSubmit,
		readonlyMessage,
		onConfigureOAuth,
		canConfigureOAuthCredentials = true
	}: Props = $props();
	function getType(entry?: MCPCatalogEntry | MCPCatalogServer) {
		if (!entry) return undefined;
		if (entry.type === 'mcpserver') {
			return 'multi';
		} else {
			// For catalog entries, determine type based on runtime
			const catalogEntry = entry as MCPCatalogEntry;
			const runtime = catalogEntry.manifest.runtime;
			return runtime === 'remote' || runtime === 'openapi' ? runtime : 'hosted';
		}
	}

	let type = $derived(getType(entry) ?? newType);
	let savedEntry = $state<MCPCatalogEntry | MCPCatalogServer>();
	let selectRulesDialog = $state<ReturnType<typeof SelectMcpAccessControlRules>>();
	let showRequired = $state<Record<string, boolean>>({});
	let showInvalid = $state<Record<string, boolean>>({});
	let loading = $state(false);
	let disposed = false;
	let destinationValidationController: AbortController | undefined;
	onDestroy(() => {
		disposed = true;
		destinationValidationController?.abort();
	});

	function handleCancel() {
		destinationValidationController?.abort();
		onCancel?.();
	}

	let openAPIImporting = $state(false);
	let mcpResourceDefaults = $state<MCPResourceRequirements>();
	let mcpTunnels = $state<MCPTunnel[]>();
	let secretBindingTargets = $state<MCPAllowedSecretBindingTarget[]>();

	let formData = $state<RuntimeFormData>(untrack(() => convertToFormData(entry)));
	let openAPIImported = $state(untrack(() => Boolean(entry || initialOpenAPIImport)));
	let importedBaseURL = $state(untrack(() => initialOpenAPIImport?.result.baseURL ?? ''));
	let destinationValidation = $state<OpenAPIDestinationValidation | undefined>(
		untrack(() => initialOpenAPIImport?.result.destinationValidation)
	);
	let overrideValidation = $state<OpenAPIDestinationValidation>();

	function completeOpenAPIImport(
		config: OpenAPIRuntimeConfig,
		result: OpenAPIImportResult,
		metadata: OpenAPIMetadata
	) {
		formData.openAPIConfig = config;
		openAPIImported = true;
		importedBaseURL = result.baseURL;
		destinationValidation = result.destinationValidation;
		overrideValidation = undefined;
		formData.config ??= [];
		for (const header of result.suggestedHeaders) {
			if (
				!formData.config.some((existing) => existing.key.toLowerCase() === header.key.toLowerCase())
			) {
				formData.config.push(header);
			}
		}
		for (const key of ['name', 'description', 'shortDescription', 'icon'] as const) {
			if (metadata[key] !== undefined) formData[key] = metadata[key];
		}
	}

	const isAtLeastPowerUserPlus = $derived(profile.current?.groups.includes(Group.POWERUSER_PLUS));
	const canConfigureTunnels = $derived(
		entity === 'catalog' && type === 'remote' && Boolean(profile.current.isAdmin?.())
	);
	const showEgressDomains = $derived(!!version.current.mcpNetworkPolicyEnabled);
	const secretBoundHeaders = $derived(
		(type === 'multi'
			? (formData.remoteServerConfig?.headers ?? [])
			: (formData.config ?? []).filter((field) => field.usage === 'header')
		).filter((h) => hasSecretBinding(h))
	);
	const secretBindingsSupported = $derived(isKubernetesRuntimeBackend(version.current.engine));
	const canEditSecretBindings = $derived(
		secretBindingsSupported &&
			entity === 'catalog' &&
			profile.current?.isAdmin?.() &&
			!readonly &&
			(type === 'multi' || entity === 'catalog')
	);
	const editableSecretBindingTargets = $derived(
		canEditSecretBindings ? secretBindingTargets : undefined
	);
	const defaultDenyAllEgress = $derived(!!version.current.mcpDefaultDenyAllEgress);
	const shortDescriptionError = $derived(
		showRequired.shortDescription
			? m.mcps_catalog_form_short_description_required()
			: m.mcps_catalog_form_short_description_max({
					max: MAX_CATALOG_ENTRY_SHORT_DESCRIPTION_LENGTH
				})
	);
	const hasShortDescriptionError = $derived(
		showRequired.shortDescription ?? showInvalid.shortDescription
	);

	function defaultNpxConfig() {
		return { package: '', args: [], egressDomains: [], denyAllEgress: undefined };
	}

	function defaultUvxConfig() {
		return { package: '', command: '', args: [], egressDomains: [], denyAllEgress: undefined };
	}

	function defaultResourceRuntimeConfig() {
		return {
			requests: { cpu: '', memory: '' },
			limits: { cpu: '', memory: '' }
		};
	}

	function defaultContainerizedConfig() {
		return {
			image: '',
			port: 0,
			path: '',
			healthzPath: '',
			command: '',
			args: [],
			egressDomains: [],
			denyAllEgress: undefined
		};
	}

	function normalizeNpxConfig(config?: RuntimeFormData['npxConfig']) {
		return config ? { ...defaultNpxConfig(), ...config } : defaultNpxConfig();
	}

	function normalizeUvxConfig(config?: RuntimeFormData['uvxConfig']) {
		return config ? { ...defaultUvxConfig(), ...config } : defaultUvxConfig();
	}

	function normalizeContainerizedConfig(config?: RuntimeFormData['containerizedConfig']) {
		return config ? { ...defaultContainerizedConfig(), ...config } : defaultContainerizedConfig();
	}

	function normalizeResourceRuntimeConfig(config?: RuntimeFormData['resources']) {
		return config
			? { ...defaultResourceRuntimeConfig(), ...config }
			: defaultResourceRuntimeConfig();
	}

	function convertToFormData(item?: MCPCatalogEntry | MCPCatalogServer): RuntimeFormData {
		if (!item) {
			// Default initialization for new servers
			const isHostedType = type === 'hosted' || type === 'openapi';
			return {
				categories: [''],
				injectObotHeaders: [],
				metadata: undefined,
				name: '',
				shortDescription: '',
				description: '',
				env: [],
				icon: '',
				serverUserType: isHostedType && entity === 'catalog' ? 'multiUser' : 'singleUser',
				runtime: type === 'openapi' ? 'openapi' : ('npx' as Runtime),
				config:
					type !== 'multi'
						? structuredClone($state.snapshot(initialOpenAPIImport?.result.suggestedHeaders ?? []))
						: undefined,
				openAPIConfig:
					type === 'openapi'
						? structuredClone(
								$state.snapshot(initialOpenAPIImport?.config ?? { source: { url: '' } })
							)
						: undefined,
				resources: type !== 'remote' ? defaultResourceRuntimeConfig() : undefined,
				npxConfig: defaultNpxConfig(),
				uvxConfig: undefined,
				containerizedConfig: undefined,
				remoteConfig: undefined,
				remoteServerConfig: undefined,
				multiUserConfig: isHostedType ? { userDefinedHeaders: [] } : undefined,
				...initialOpenAPIImport?.result.suggestedMetadata
			};
		}

		if (item.type === 'mcpserver') {
			// Handle MCPCatalogServer (multi-user servers)
			const server = item as MCPCatalogServer;
			const manifest = server.manifest;

			const formData: RuntimeFormData = {
				categories: manifest.metadata?.categories?.split(',').filter((c) => c.trim()) ?? [''],
				metadata: manifest.metadata,
				icon: manifest.icon ?? '',
				name: manifest.name ?? '',
				shortDescription: manifest.shortDescription ?? '',
				description: manifest.description ?? '',
				serverUserType: 'multiUser',
				env: getManifestConfiguration(manifest).env?.map((env) => ({ ...env, value: '' })) ?? [],
				runtime: manifest.runtime,
				injectObotHeaders: [...(manifest.injectObotHeaders ?? [])],
				resources: normalizeResourceRuntimeConfig(manifest.resources),
				npxConfig: undefined,
				uvxConfig: undefined,
				containerizedConfig: undefined,
				remoteConfig: undefined,
				remoteServerConfig: undefined,
				multiUserConfig: {
					userDefinedHeaders: (manifest.config ?? []).filter(
						(field) => field.usage === 'header' && field.userAllowed
					)
				}
			};

			// Initialize the appropriate runtime config based on the runtime type
			switch (manifest.runtime) {
				case 'npx':
					formData.npxConfig = normalizeNpxConfig(manifest.npxConfig);
					formData.startupTimeoutSeconds = manifest.npxConfig?.startupTimeoutSeconds;
					break;
				case 'uvx':
					formData.uvxConfig = normalizeUvxConfig(manifest.uvxConfig);
					formData.startupTimeoutSeconds = manifest.uvxConfig?.startupTimeoutSeconds;
					break;
				case 'containerized':
					formData.containerizedConfig = normalizeContainerizedConfig(manifest.containerizedConfig);
					formData.startupTimeoutSeconds = manifest.containerizedConfig?.startupTimeoutSeconds;
					break;
				case 'remote':
					formData.remoteServerConfig = manifest.remoteConfig
						? {
								url: manifest.remoteConfig.url,
								scopes: manifest.remoteConfig.scopes,
								headers:
									getManifestConfiguration(manifest).headers.map((h) => ({ ...h, value: '' })) ??
									[],
								localhostCallbackEnabled: manifest.remoteConfig.localhostCallbackEnabled,
								localhostCallbackPath: manifest.remoteConfig.localhostCallbackPath,
								tunnelName: manifest.remoteConfig.tunnelName
							}
						: { url: '', headers: [] };
					break;
			}

			return formData;
		} else {
			// Handle MCPCatalogEntry (catalog entries)
			const entry = item as MCPCatalogEntry;
			const manifest = entry.manifest;

			const formData: RuntimeFormData = {
				categories: manifest.metadata?.categories?.split(',').filter((c) => c.trim()) ?? [''],
				metadata: manifest.metadata,
				name: manifest.name ?? '',
				icon: manifest.icon ?? '',
				shortDescription: manifest.shortDescription ?? '',
				env: [],
				config: manifest.config?.map((config) => ({ ...config, value: config.value ?? '' })) ?? [],
				openAPIConfig: manifest.openAPIConfig
					? structuredClone($state.snapshot(manifest.openAPIConfig))
					: undefined,
				description: manifest.description ?? '',
				serverUserType: 'multiUser',
				runtime: manifest.runtime,
				injectObotHeaders: [...(manifest.injectObotHeaders ?? [])],
				resources: normalizeResourceRuntimeConfig(manifest.resources),
				npxConfig: undefined,
				uvxConfig: undefined,
				containerizedConfig: undefined,
				remoteConfig: undefined,
				remoteServerConfig: undefined,
				multiUserConfig: undefined
			};

			// Initialize the appropriate runtime config based on the runtime type
			switch (manifest.runtime) {
				case 'npx':
					formData.npxConfig = normalizeNpxConfig(manifest.npxConfig);
					formData.startupTimeoutSeconds = manifest.npxConfig?.startupTimeoutSeconds;
					break;
				case 'uvx':
					formData.uvxConfig = normalizeUvxConfig(manifest.uvxConfig);
					formData.startupTimeoutSeconds = manifest.uvxConfig?.startupTimeoutSeconds;
					break;
				case 'containerized':
					formData.containerizedConfig = normalizeContainerizedConfig(manifest.containerizedConfig);
					formData.startupTimeoutSeconds = manifest.containerizedConfig?.startupTimeoutSeconds;
					break;
				case 'remote':
					formData.remoteConfig = manifest.remoteConfig || { fixedURL: '' };
					break;
			}

			return formData;
		}
	}

	async function revealCatalogServer(id: string, entryId: string, entity: 'workspace' | 'catalog') {
		try {
			const revealFn =
				entity === 'workspace'
					? UserService.revealWorkspaceMCPCatalogServer
					: AdminService.revealMcpCatalogServer;
			const response = await revealFn(id, entryId);

			// Update environment variables with revealed values
			if (formData.env) {
				formData.env = formData.env.map((env) => ({
					...env,
					value: response[env.key] ?? ''
				}));
			}

			// Update headers in the appropriate runtime config based on runtime type
			if (formData.runtime === 'remote') {
				if (formData.remoteConfig?.headers) {
					formData.remoteConfig.headers = formData.remoteConfig.headers.map((header) => ({
						...header,
						value: response[header.key] ?? ''
					}));
				}
				if (formData.remoteServerConfig?.headers) {
					formData.remoteServerConfig.headers = formData.remoteServerConfig.headers.map(
						(header) => ({
							...header,
							value: response[header.key] ?? ''
						})
					);
				}
			}
		} catch (error) {
			if (error instanceof HttpError && error.statusCode === 404) {
				// ignore, 404 means no credentials were set
				return;
			}
			// Re-throw other errors
			throw error;
		}
	}

	// Static configuration values are stored by Obot and omitted from the entry manifest, so they
	// are revealed separately to edit them.
	async function revealCatalogEntry(id: string, entryId: string, entity: 'workspace' | 'catalog') {
		if (!formData.config?.some((field) => field.static)) return;
		try {
			const revealFn =
				entity === 'workspace'
					? UserService.revealWorkspaceMCPCatalogEntry
					: AdminService.revealMCPCatalogEntry;
			const response = await revealFn(id, entryId, { dontLogErrors: true });
			formData.config = formData.config?.map((field) =>
				field.static && !field.value ? { ...field, value: response[field.key] ?? '' } : field
			);
		} catch (error) {
			// Static fields submitted without a value keep their stored values, so the form remains usable.
			console.error('Failed to reveal static configuration:', error);
		}
	}

	// Runtime change handler
	function handleRuntimeChange(newRuntime: Runtime) {
		formData.runtime = newRuntime;
		openAPIImported = false;
		importedBaseURL = '';
		destinationValidation = undefined;
		overrideValidation = undefined;

		// Clear all runtime configs first
		formData.npxConfig = undefined;
		formData.uvxConfig = undefined;
		formData.containerizedConfig = undefined;
		formData.openAPIConfig = undefined;
		formData.remoteConfig = undefined;
		formData.remoteServerConfig = undefined;

		if (newRuntime === 'remote') {
			formData.resources = undefined;
		} else if (!formData.resources) {
			formData.resources = defaultResourceRuntimeConfig();
		}

		// Initialize the appropriate config based on the new runtime
		switch (newRuntime) {
			case 'openapi':
				formData.openAPIConfig = { source: {} };
				break;
			case 'npx':
				formData.npxConfig = defaultNpxConfig();
				break;
			case 'uvx':
				formData.uvxConfig = defaultUvxConfig();
				break;
			case 'containerized':
				formData.containerizedConfig = defaultContainerizedConfig();
				break;
			case 'remote':
				if (type === 'multi') {
					formData.remoteServerConfig = { url: '', headers: [] };
				} else {
					formData.remoteConfig = { fixedURL: '', headers: [] };
				}
				break;
		}
	}

	function loadSecretBindingTargets() {
		AdminService.listMCPSecretBindingTargets({ dontLogErrors: true })
			.then((targets) => {
				secretBindingTargets = targets;
			})
			.catch((err) => {
				secretBindingTargets = [];
				notifications.add(m.mcps_catalog_form_load_secrets_failed({ error: String(err) }));
			});
	}

	function stripSecretBindingSource<T extends object>(field: T) {
		const rest = { ...field } as T & {
			secretBindingSource?: string;
			userAllowed?: boolean;
		};
		delete rest.secretBindingSource;
		delete rest.userAllowed;
		return rest;
	}

	function hasDuplicateConfigKeys() {
		const keys = (formData.config ?? [])
			.map(({ key }) => {
				const trimmed = key.trim();
				return formData.runtime === 'openapi' ? trimmed.toLowerCase() : trimmed;
			})
			.filter(Boolean);
		return new Set(keys).size !== keys.length;
	}

	onMount(() => {
		// Read-only admin users view the configuration without its secret values. This covers auditors too, who
		// may not reveal catalog values either.
		const canReveal = !(readonly && profile.current.isAdminReadonly?.());
		if (canReveal && entry?.type === 'mcpserver' && id) {
			revealCatalogServer(id, entry.id, entity);
		} else if (canReveal && entry && id) {
			revealCatalogEntry(id, entry.id, entity);
		}
		if (version.current.engine === 'kubernetes') {
			UserService.getK8sResourceDefaults()
				.then((defaults) => {
					mcpResourceDefaults = defaults;
				})
				.catch((err) => {
					console.error('Failed to load Kubernetes resource defaults:', err);
				});
		}
		if (canEditSecretBindings) {
			loadSecretBindingTargets();
		}
		if (canConfigureTunnels) {
			AdminService.listMCPTunnels()
				.then((tunnels) => {
					mcpTunnels = tunnels;
				})
				.catch((err) => {
					mcpTunnels = [];
					console.error('Failed to load MCP tunnels:', err);
				});
		}
	});

	function convertToEntryManifest(formData: RuntimeFormData): MCPCatalogEntryServerManifest {
		const { categories, metadata, ...baseData } = formData;
		const startupTimeoutSeconds = baseData.startupTimeoutSeconds;
		const startupTimeoutConfig =
			typeof startupTimeoutSeconds === 'number' &&
			Number.isInteger(startupTimeoutSeconds) &&
			startupTimeoutSeconds > 0
				? { startupTimeoutSeconds }
				: {};

		const resources =
			baseData.runtime !== 'remote' ? sanitizeResourceRuntimeConfig(baseData.resources) : undefined;

		// Build base manifest structure
		const manifest: MCPCatalogEntryServerManifest = {
			name: baseData.name,
			description: baseData.description,
			...(baseData.shortDescription !== undefined
				? { shortDescription: baseData.shortDescription }
				: {}),
			icon: baseData.icon,
			config: baseData.config?.map((field) => {
				const config = stripSecretBindingSource(field);
				// Secret-bound values are never stored as static configuration.
				return config.secretBinding ? { ...config, static: false } : config;
			}),
			runtime: baseData.runtime,
			injectObotHeaders: supportsObotHeaders(baseData.runtime)
				? baseData.injectObotHeaders
				: undefined,
			...(resources ? { resources } : {}),
			...convertCategoriesToMetadata(categories, metadata)
		};

		// Add runtime-specific config based on the runtime type
		switch (baseData.runtime) {
			case 'openapi':
				if (baseData.openAPIConfig) {
					manifest.openAPIConfig = {
						source: baseData.openAPIConfig.source,
						baseURL: baseData.openAPIConfig.baseURL,
						egressDomains: sanitizeEgressDomains(baseData.openAPIConfig.egressDomains),
						denyAllEgress: baseData.openAPIConfig.denyAllEgress
					};
				}
				break;
			case 'npx':
				if (baseData.npxConfig) {
					manifest.npxConfig = {
						package: baseData.npxConfig.package,
						args: baseData.npxConfig.args?.filter((arg) => arg.trim()) || [],
						egressDomains: sanitizeEgressDomains(baseData.npxConfig.egressDomains),
						denyAllEgress: baseData.npxConfig.denyAllEgress,
						...startupTimeoutConfig
					};
				}
				break;
			case 'uvx':
				if (baseData.uvxConfig) {
					manifest.uvxConfig = {
						package: baseData.uvxConfig.package,
						command: baseData.uvxConfig.command || undefined,
						args: baseData.uvxConfig.args?.filter((arg) => arg.trim()) || [],
						egressDomains: sanitizeEgressDomains(baseData.uvxConfig.egressDomains),
						denyAllEgress: baseData.uvxConfig.denyAllEgress,
						...startupTimeoutConfig
					};
				}
				break;
			case 'containerized':
				if (baseData.containerizedConfig) {
					manifest.containerizedConfig = {
						image: baseData.containerizedConfig.image,
						port: baseData.containerizedConfig.port,
						path: baseData.containerizedConfig.path,
						healthzPath: baseData.containerizedConfig.healthzPath?.trim() || undefined,
						command: baseData.containerizedConfig.command || undefined,
						args: baseData.containerizedConfig.args?.filter((arg) => arg.trim()) || [],
						egressDomains: sanitizeEgressDomains(baseData.containerizedConfig.egressDomains),
						denyAllEgress: baseData.containerizedConfig.denyAllEgress,
						...startupTimeoutConfig
					};
				}
				break;
			case 'remote':
				if (baseData.remoteConfig) {
					manifest.remoteConfig = {
						fixedURL: baseData.remoteConfig.fixedURL?.trim() || undefined,
						hostname: baseData.remoteConfig.hostname?.trim() || undefined,
						urlTemplate: baseData.remoteConfig.urlTemplate?.trim() || undefined,
						staticOAuthRequired: baseData.remoteConfig.staticOAuthRequired,
						scopes: baseData.remoteConfig.scopes,
						localhostCallbackEnabled: baseData.remoteConfig.localhostCallbackEnabled,
						localhostCallbackPath: baseData.remoteConfig.localhostCallbackPath?.trim() || undefined,
						tunnelName: baseData.remoteConfig.tunnelName?.trim() || undefined
					};
				}
				break;
		}

		return manifest;
	}

	function omitSecretValuesFromServerManifest(
		serverManifest: ReturnType<typeof convertServerRuntimeFormDataToManifest>
	): ReturnType<typeof convertServerRuntimeFormDataToManifest> {
		const manifest = { ...serverManifest.manifest };
		if (manifest.config) {
			manifest.config = manifest.config.map(({ value: _value, ...rest }) => {
				return { value: '', ...rest };
			});
		}
		return { ...serverManifest, manifest };
	}

	async function handleEntrySubmit(id: string) {
		const manifest = convertToEntryManifest(formData);

		let response: MCPCatalogEntry;
		if (entry) {
			const updateEntryFn =
				entity === 'workspace'
					? UserService.updateWorkspaceMCPCatalogEntry
					: AdminService.updateMCPCatalogEntry;
			response = await updateEntryFn(id, entry.id, manifest);
		} else {
			const createEntryFn =
				entity === 'workspace'
					? UserService.createWorkspaceMCPCatalogEntry
					: AdminService.createMCPCatalogEntry;
			response = await createEntryFn(id, manifest);
		}

		// TODO: header fixed values
		return response;
	}

	async function handleServerSubmit(id: string) {
		const serverManifest = convertServerRuntimeFormDataToManifest(formData);

		let response: MCPCatalogServer;
		if (entry) {
			const updateServerFn =
				entity === 'workspace'
					? UserService.updateWorkspaceMCPCatalogServer
					: AdminService.updateMCPCatalogServer;
			response = await updateServerFn(
				id,
				entry.id,
				omitSecretValuesFromServerManifest(serverManifest).manifest
			);
		} else {
			const createServerFn =
				entity === 'workspace'
					? UserService.createWorkspaceMCPCatalogServer
					: AdminService.createMCPCatalogServer;
			response = await createServerFn(id, omitSecretValuesFromServerManifest(serverManifest));
		}

		const configValues = Object.fromEntries(
			(serverManifest.manifest.config ?? [])
				.filter((field) => !field.userAllowed && field.key && field.value)
				.map((field) => [field.key, field.value])
		);

		// Configure the server with the collected values if any exist
		if (Object.keys(configValues).length > 0) {
			const configureFn =
				entity === 'workspace'
					? UserService.configureWorkspaceMCPCatalogServer
					: AdminService.configureMCPCatalogServer;
			await configureFn(id, response.id, configValues);
		}

		return response;
	}

	async function handleSubmit() {
		if (!id || disposed || loading || (formData.runtime === 'openapi' && openAPIImporting)) return;
		if (formData.runtime === 'openapi' && formData.openAPIConfig) {
			formData.openAPIConfig = normalizeOpenAPIConfig(formData.openAPIConfig);
		}

		// reset
		showRequired = {};
		showInvalid = {};

		const validationData =
			type !== 'multi' ? { ...formData, env: formData.config ?? [] } : formData;
		const { required, invalid } = validateRuntimeForm(validationData, type, false, openAPIImported);
		if (
			formData.runtime === 'openapi' &&
			destinationValidation?.valid === false &&
			!formData.openAPIConfig?.baseURL?.trim()
		) {
			required.openAPIBaseURL = true;
		}
		if (type !== 'multi' && hasDuplicateConfigKeys()) {
			invalid.env = true;
		}
		if (Object.keys(required).length > 0 || Object.keys(invalid).length > 0) {
			showRequired = required;
			showInvalid = invalid;
			highlightFirstAvailableField({ ...required, ...invalid }, CATALOG_SERVER_FIELD_IDS);
			return;
		}

		loading = true;
		try {
			if (formData.runtime === 'openapi' && formData.openAPIConfig?.baseURL?.trim()) {
				const previewConfig = $state.snapshot(formData.openAPIConfig);
				const controller = new AbortController();
				destinationValidationController = controller;
				let validation: OpenAPIDestinationValidation;
				try {
					validation = await validateOpenAPIDestination(previewConfig, controller.signal);
				} catch (error) {
					if (!disposed && !controller.signal.aborted) notifications.add(error);
					loading = false;
					return;
				} finally {
					if (destinationValidationController === controller) {
						destinationValidationController = undefined;
					}
				}

				if (
					disposed ||
					controller.signal.aborted ||
					openAPIImporting ||
					formData.openAPIConfig?.baseURL !== previewConfig.baseURL ||
					formData.openAPIConfig?.source.url !== previewConfig.source.url ||
					formData.openAPIConfig?.source.content !== previewConfig.source.content
				) {
					loading = false;
					return;
				}
				overrideValidation = validation;
				if (!overrideValidation.valid) {
					showInvalid.openAPIBaseURL = true;
					highlightFirstAvailableField({ openAPIBaseURL: true }, CATALOG_SERVER_FIELD_IDS);
					loading = false;
					return;
				}
			}
			const handleFns = {
				hosted: handleEntrySubmit,
				openapi: handleEntrySubmit,
				multi: handleServerSubmit,
				remote: handleEntrySubmit
			};
			const entryResponse = await handleFns[type](id);
			savedEntry = entryResponse;

			// Check if OAuth config is needed - redirect to detail page first, then show modal there
			if (!entry && type === 'remote' && formData.remoteConfig?.staticOAuthRequired) {
				loading = false;
				onSubmit?.(entryResponse, 'requires-oauth-config');
				return;
			}

			const existingRules = isAtLeastPowerUserPlus
				? entity === 'workspace'
					? await UserService.listWorkspaceAccessControlRules(id)
					: await AdminService.listAccessControlRules()
				: [];
			const hasEverythingEveryoneRule = existingRules.some(
				(rule) =>
					rule.subjects?.some((s) => s.id === '*') && rule.resources?.some((r) => r.id === '*')
			);
			const showSetAccessPolicy = isAtLeastPowerUserPlus && !entry && !hasEverythingEveryoneRule;
			if (showSetAccessPolicy) {
				await selectRulesDialog?.open();
				loading = false;
				return;
			}
			loading = false;
			formData = convertToFormData(entryResponse);
			if (entryResponse.type !== 'mcpserver') {
				await revealCatalogEntry(id, entryResponse.id, entity);
			}
			onSubmit?.(entryResponse, m.mcps_catalog_form_entry_updated());
		} catch (error) {
			loading = false;
			throw error;
		}
	}

	function updateRequired(field: string) {
		delete showRequired[field];
	}

	function updateInvalid(field: string) {
		delete showInvalid[field];
	}

	function handleFormSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (
			e.submitter instanceof HTMLElement &&
			e.submitter.getAttribute('data-form-action') !== 'save'
		) {
			return;
		}
		handleSubmit();
	}
</script>

<form
	class="flex flex-col gap-8"
	novalidate
	onsubmit={handleFormSubmit}
	aria-describedby={Object.keys(showRequired).length > 0
		? CATALOG_SERVER_FIELD_IDS.formError
		: undefined}
>
	<section class="paper p-4" id={CATALOG_SERVER_FIELD_IDS.serverFormDetails}>
		<div class="flex flex-col gap-8">
			{#if readonly && readonlyMessage}
				<div class="notification-info p-3 text-sm font-light" role="status">
					<div class="flex items-center gap-3">
						<Info class="size-6" aria-hidden="true" />
						<div>
							{@render readonlyMessage()}
						</div>
					</div>
				</div>
			{/if}

			<div class="flex flex-col gap-1" id={`${CATALOG_SERVER_FIELD_IDS.name}-container`}>
				<label
					for={CATALOG_SERVER_FIELD_IDS.name}
					class={twMerge('text-sm font-light capitalize', showRequired.name && 'error')}
				>
					{m.core_name()}
					{#if !readonly}
						<span class={showRequired.name ? 'text-error' : ''} aria-hidden="true">*</span>
						<span class="sr-only">{m.mcps_catalog_required_sr()}</span>
					{/if}
				</label>
				<input
					type="text"
					id={CATALOG_SERVER_FIELD_IDS.name}
					name="name"
					bind:value={formData.name}
					class={twMerge('text-input-filled dark:bg-base-100', showRequired.name && 'error')}
					disabled={readonly}
					aria-required={!readonly ? 'true' : undefined}
					aria-invalid={showRequired.name ? 'true' : undefined}
					aria-describedby={showRequired.name ? CATALOG_SERVER_FIELD_IDS.nameError : undefined}
					oninput={() => {
						updateRequired('name');
					}}
				/>
				{#if showRequired.name}
					<p id={CATALOG_SERVER_FIELD_IDS.nameError} class="text-xs text-error" role="alert">
						{m.mcps_name_required()}
					</p>
				{/if}
			</div>

			<div class="flex flex-col gap-1" id={`${CATALOG_SERVER_FIELD_IDS.description}-container`}>
				<span id={CATALOG_SERVER_FIELD_IDS.description} class="text-sm font-light capitalize">
					{m.core_description()}
					<span id={CATALOG_SERVER_FIELD_IDS.descriptionHint} class="text-muted-content text-xs">
						{m.mcps_catalog_markdown_supported()}
					</span>
				</span>
				<MarkdownInput
					bind:value={formData.description}
					disabled={readonly}
					placeholder={m.mcps_catalog_form_description_placeholder()}
					labelledBy={CATALOG_SERVER_FIELD_IDS.description}
					describedBy={CATALOG_SERVER_FIELD_IDS.descriptionHint}
				/>
			</div>

			<div
				class="flex flex-col gap-1"
				id={`${CATALOG_SERVER_FIELD_IDS.shortDescription}-container`}
			>
				<label
					for={CATALOG_SERVER_FIELD_IDS.shortDescription}
					class={twMerge('text-sm font-light capitalize', hasShortDescriptionError && 'error')}
				>
					{m.mcps_catalog_form_short_description()}
					{#if !readonly}
						<span class={hasShortDescriptionError ? 'text-error' : ''} aria-hidden="true">*</span>
						<span class="sr-only">{m.mcps_catalog_required_sr()}</span>
					{/if}
					<span
						id={CATALOG_SERVER_FIELD_IDS.shortDescriptionHint}
						class="text-muted-content text-xs"
					>
						{m.mcps_catalog_form_max_characters({
							max: MAX_CATALOG_ENTRY_SHORT_DESCRIPTION_LENGTH
						})}
					</span>
				</label>
				<input
					type="text"
					id={CATALOG_SERVER_FIELD_IDS.shortDescription}
					name="shortDescription"
					bind:value={formData.shortDescription}
					class={twMerge('text-input-filled dark:bg-base-100', hasShortDescriptionError && 'error')}
					disabled={readonly}
					placeholder={m.mcps_catalog_form_short_description_placeholder()}
					maxlength={MAX_CATALOG_ENTRY_SHORT_DESCRIPTION_LENGTH}
					aria-required={!readonly ? 'true' : undefined}
					aria-describedby={`${CATALOG_SERVER_FIELD_IDS.shortDescriptionHint} ${CATALOG_SERVER_FIELD_IDS.shortDescriptionCount}`}
					aria-invalid={hasShortDescriptionError ? 'true' : undefined}
					aria-errormessage={hasShortDescriptionError
						? CATALOG_SERVER_FIELD_IDS.shortDescriptionError
						: undefined}
					oninput={() => {
						updateInvalid('shortDescription');
						updateRequired('shortDescription');
					}}
				/>
				<div class="flex justify-between gap-4">
					{#if hasShortDescriptionError}
						<p
							id={CATALOG_SERVER_FIELD_IDS.shortDescriptionError}
							class="text-xs text-error"
							role="alert"
						>
							{shortDescriptionError}
						</p>
					{:else}
						<p></p>
					{/if}
					<span
						id={CATALOG_SERVER_FIELD_IDS.shortDescriptionCount}
						class={twMerge(
							'pl-0.5 text-xs text-muted-content flex justify-end',
							showInvalid.shortDescription && 'text-error'
						)}
						aria-live="polite"
					>
						{Array.from(formData.shortDescription ?? '').length} / {MAX_CATALOG_ENTRY_SHORT_DESCRIPTION_LENGTH}
					</span>
				</div>
			</div>

			<div class="flex flex-col gap-1" id={`${CATALOG_SERVER_FIELD_IDS.icon}-container`}>
				<label for={CATALOG_SERVER_FIELD_IDS.icon} class="text-sm font-light capitalize"
					>{m.mcps_catalog_form_icon_url()}</label
				>
				<input
					type="text"
					id={CATALOG_SERVER_FIELD_IDS.icon}
					name="icon"
					bind:value={formData.icon}
					class="text-input-filled dark:bg-base-100"
					disabled={readonly}
					inputmode="url"
					autocomplete="off"
				/>
			</div>
		</div>
	</section>

	<!-- Runtime Selection -->
	{#if type !== 'openapi'}
		<RuntimeSelector
			bind:runtime={formData.runtime}
			serverType={type === 'multi' && entry?.manifest.runtime === 'remote' ? 'remote' : type}
			{readonly}
			onRuntimeChange={handleRuntimeChange}
		/>
	{/if}

	<!-- Runtime-specific Forms -->
	<div class="flex flex-col gap-8" id={`${CATALOG_SERVER_FIELD_IDS.runtimeConfiguration}`}>
		{#if formData.runtime === 'npx' && formData.npxConfig}
			<NpxRuntimeForm
				bind:config={formData.npxConfig}
				{showEgressDomains}
				{defaultDenyAllEgress}
				bind:startupTimeoutSeconds={formData.startupTimeoutSeconds}
				{readonly}
				{showRequired}
				onFieldChange={updateRequired}
			/>
		{:else if formData.runtime === 'uvx' && formData.uvxConfig}
			<UvxRuntimeForm
				bind:config={formData.uvxConfig}
				{showEgressDomains}
				{defaultDenyAllEgress}
				bind:startupTimeoutSeconds={formData.startupTimeoutSeconds}
				{readonly}
				{showRequired}
				onFieldChange={updateRequired}
			/>
		{:else if formData.runtime === 'containerized' && formData.containerizedConfig}
			<ContainerizedRuntimeForm
				bind:config={formData.containerizedConfig}
				bind:injectObotHeaders={formData.injectObotHeaders}
				{showEgressDomains}
				{defaultDenyAllEgress}
				bind:startupTimeoutSeconds={formData.startupTimeoutSeconds}
				{readonly}
				{showRequired}
				onFieldChange={updateRequired}
			/>
		{:else if formData.runtime === 'openapi' && formData.openAPIConfig && id}
			<OpenAPIConfiguration
				bind:config={formData.openAPIConfig}
				onEditingChange={(editing) => (openAPIImporting = editing)}
				{showEgressDomains}
				{defaultDenyAllEgress}
				imported={openAPIImported}
				{importedBaseURL}
				{destinationValidation}
				{overrideValidation}
				{readonly}
				current={{
					name: formData.name,
					description: formData.description,
					shortDescription: formData.shortDescription,
					icon: formData.icon
				}}
				onComplete={completeOpenAPIImport}
				onBaseURLChange={() => {
					overrideValidation = undefined;
					updateRequired('openAPIBaseURL');
					updateInvalid('openAPIBaseURL');
				}}
				showBaseURLError={showRequired.openAPIBaseURL || showInvalid.openAPIBaseURL}
			/>
		{:else if formData.runtime === 'remote' && type === 'multi' && formData.remoteServerConfig}
			<RemoteRuntimeForm
				canQueryScopes={Boolean(profile.current?.isAdmin?.())}
				bind:config={formData.remoteServerConfig}
				bind:injectObotHeaders={formData.injectObotHeaders}
				variant="server"
				advertisedScopes={entry && 'oauthMetadata' in entry
					? entry.oauthMetadata?.protectedResourceMetadata?.scopes_supported
					: undefined}
				{readonly}
				{showRequired}
				{showInvalid}
				onFieldChange={updateRequired}
				isNewEntry={!entry}
				{onConfigureOAuth}
				{canConfigureOAuthCredentials}
				secretBindingTargets={editableSecretBindingTargets}
			>
				{#snippet afterHeaders()}
					{#if secretBoundHeaders.length > 0}
						<CustomConfigurationForm
							bind:config={formData.env}
							{readonly}
							serverUserType={formData.serverUserType}
							{secretBoundHeaders}
							showRequired={showRequired.env}
							showInvalid={showInvalid.env}
						/>
					{/if}
				{/snippet}
			</RemoteRuntimeForm>
		{:else if formData.runtime === 'remote' && formData.remoteConfig}
			<RemoteRuntimeForm
				canQueryScopes={Boolean(profile.current?.isAdmin?.())}
				bind:config={formData.remoteConfig}
				bind:injectObotHeaders={formData.injectObotHeaders}
				hideHeaders={type !== 'multi'}
				tunnels={canConfigureTunnels ? mcpTunnels : undefined}
				tunnelsLoading={canConfigureTunnels && mcpTunnels === undefined}
				{readonly}
				{showRequired}
				{showInvalid}
				onFieldChange={updateRequired}
				isNewEntry={!entry}
				{onConfigureOAuth}
				{canConfigureOAuthCredentials}
			/>
		{/if}
	</div>

	{#if version.current.engine === 'kubernetes' && formData.runtime !== 'remote' && formData.resources}
		<ResourceRuntimeForm
			bind:config={formData.resources}
			{readonly}
			defaultResources={mcpResourceDefaults}
		/>
	{/if}

	{#if type !== 'multi'}
		<CatalogConfigurationForm
			bind:config={formData.config}
			headersOnly={formData.runtime === 'openapi'}
			hasDuplicateKeys={formData.runtime === 'openapi' && hasDuplicateConfigKeys()}
			{readonly}
			secretBindingTargets={editableSecretBindingTargets}
			showRequired={showRequired.env}
			showInvalid={showInvalid.env}
		/>
	{:else if formData.runtime !== 'remote'}
		<CustomConfigurationForm
			bind:config={formData.env}
			{readonly}
			serverUserType={formData.serverUserType}
			{secretBoundHeaders}
			secretBindingTargets={editableSecretBindingTargets}
			showRequired={showRequired.env}
			showInvalid={showInvalid.env}
		/>
	{/if}

	{#if type === 'multi' && formData.multiUserConfig}
		<MultiUserHeadersForm bind:headers={formData.multiUserConfig.userDefinedHeaders} {readonly} />
	{/if}

	{#if !readonly}
		<div
			class="bg-base-200 dark:bg-base-100 sticky bottom-0 left-0 flex w-[calc(100%+2em)] -translate-x-4 items-center justify-end gap-4 p-4 md:w-[calc(100%+4em)] md:-translate-x-8 md:px-8"
		>
			{#if Object.keys(showRequired).length > 0}
				<span
					id={CATALOG_SERVER_FIELD_IDS.formError}
					class="text-sm font-medium text-error"
					role="alert"
					tabindex="-1"
				>
					{m.mcps_catalog_fill_required_fields()}
				</span>
			{/if}
			<button
				type="button"
				class="btn btn-secondary flex items-center gap-1"
				onclick={handleCancel}
				id={CATALOG_SERVER_FIELD_IDS.cancelBtn}
			>
				{m.common_cancel()}
			</button>
			<button
				type="submit"
				data-form-action="save"
				class="btn btn-primary flex items-center gap-1"
				disabled={loading ||
					(formData.runtime === 'openapi' && (!openAPIImported || openAPIImporting))}
				aria-busy={loading}
				id={CATALOG_SERVER_FIELD_IDS.submitBtn}
			>
				{#if loading}
					<span aria-hidden="true">
						<Loading class="size-4" />
					</span>
					<span class="sr-only">{m.mcps_catalog_saving()}</span>
				{:else}
					{entry ? m.core_update() : m.core_save()}
				{/if}
			</button>
		</div>
	{/if}
</form>

<SelectMcpAccessControlRules
	bind:this={selectRulesDialog}
	entry={savedEntry}
	onSubmit={() => {
		if (savedEntry) {
			onSubmit?.(savedEntry, type);
		}
	}}
	{entity}
	{id}
/>
