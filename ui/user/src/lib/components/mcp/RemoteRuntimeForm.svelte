<script lang="ts">
	import FieldError from '$lib/components/form/FieldError.svelte';
	import { CATALOG_SERVER_FIELD_IDS } from '$lib/constants';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import type { MCPAllowedSecretBindingTarget, MCPTunnel, ObotHeader } from '$lib/services';
	import type {
		LegacyRemoteCatalogConfigAdmin,
		RemoteCatalogConfigAdmin,
		RemoteRuntimeConfigAdmin
	} from '$lib/services/admin/types';
	import { hasSecretBinding } from '$lib/services/user/mcp';
	import { version } from '$lib/stores';
	import Confirm from '../Confirm.svelte';
	import InfoTooltip from '../InfoTooltip.svelte';
	import Select from '../Select.svelte';
	import Toggle from '../Toggle.svelte';
	import type { SyncedTunnelAssignment } from '../admin/syncedTunnelAssignment.svelte';
	import IconButton from '../primitives/IconButton.svelte';
	import Label from './CatalogFormLabel.svelte';
	import CustomConfigurationOptions from './CustomConfigurationOptions.svelte';
	import InjectObotHeaders from './InjectObotHeaders.svelte';
	import LocalhostCallbackForm from './LocalhostCallbackForm.svelte';
	import SecretBindingPicker from './SecretBindingPicker.svelte';
	import { runtimeInvalidAttrs } from './runtimeFieldErrors';
	import { Plus, Trash2, Info, Settings, TriangleAlert } from '@lucide/svelte';
	import { untrack, type Snippet } from 'svelte';
	import { fade, slide } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		config: LegacyRemoteCatalogConfigAdmin | RemoteRuntimeConfigAdmin;
		variant?: 'catalog' | 'server';
		readonly?: boolean;
		showRequired?: Record<string, boolean>;
		showInvalid?: Record<string, boolean>;
		onFieldChange?: (field: string) => void;
		isNewEntry?: boolean;
		onConfigureOAuth?: () => void;
		canConfigureOAuthCredentials?: boolean;
		disableStaticOAuth?: boolean;
		// Stored static OAuth credentials are deleted when the entry is saved with static OAuth off.
		oauthCredentialsConfigured?: boolean;
		disableHostnameOption?: boolean;
		secretBindingTargets?: MCPAllowedSecretBindingTarget[];
		tunnels?: MCPTunnel[];
		tunnelsLoading?: boolean;
		// syncedTunnel manages a Git-synced entry's tunnel through the by-key API, outside the read-only form.
		syncedTunnel?: SyncedTunnelAssignment;
		canEditSyncedTunnel?: boolean;
		hideHeaders?: boolean;
		injectObotHeaders?: ObotHeader[];
		children?: Snippet;
		afterHeaders?: Snippet;
	}
	let {
		config = $bindable(),
		variant = 'catalog',
		readonly,
		showRequired,
		showInvalid,
		onFieldChange,
		isNewEntry,
		onConfigureOAuth,
		canConfigureOAuthCredentials = true,
		disableStaticOAuth,
		oauthCredentialsConfigured,
		disableHostnameOption,
		secretBindingTargets,
		tunnels,
		tunnelsLoading = false,
		syncedTunnel,
		canEditSyncedTunnel = false,
		hideHeaders = false,
		injectObotHeaders = $bindable(),
		children,
		afterHeaders
	}: Props = $props();

	let selectedType = $state<'fixedURL' | 'hostname' | 'urlTemplate'>(
		(config as RemoteCatalogConfigAdmin).urlTemplate &&
			(config as RemoteCatalogConfigAdmin).urlTemplate!.length > 0
			? 'urlTemplate'
			: (config as RemoteCatalogConfigAdmin).hostname &&
				  (config as RemoteCatalogConfigAdmin).hostname!.length > 0
				? 'hostname'
				: 'fixedURL'
	);

	// Any configured advanced setting keeps the section open on load and turns "Hide" into "Reset",
	// because the collapsed catalog view would hide it while it is still saved.
	let hasAdvancedSettings = $derived(
		Boolean(
			injectObotHeaders?.length ||
			(variant === 'catalog' && selectedType !== 'fixedURL') ||
			(config as RemoteCatalogConfigAdmin).hostname ||
			(config as RemoteCatalogConfigAdmin).urlTemplate ||
			((tunnels !== undefined || tunnelsLoading) &&
				(config as RemoteCatalogConfigAdmin).tunnelName) ||
			(!hideHeaders && config.headers && config.headers.length > 0) ||
			(config as RemoteCatalogConfigAdmin).staticOAuthRequired ||
			config.localhostCallbackEnabled
		)
	);
	let showAdvanced = $state(untrack(() => hasAdvancedSettings));
	let canResetAdvanced = $derived(variant === 'catalog' && !readonly && hasAdvancedSettings);

	// The assignment loads after the form renders, so open Advanced Configuration once there is one to show.
	$effect(() => {
		if (
			syncedTunnel?.revealPending ||
			syncedTunnel?.required ||
			syncedTunnel?.assignment ||
			syncedTunnel?.loadError
		)
			showAdvanced = true;
	});

	type TunnelChange =
		| { kind: 'set'; tunnelName: string }
		| { kind: 'clear' }
		| { kind: 'approve'; tunnelName: string };
	let syncedTunnelValue = $state<string>();
	let pendingTunnelChange = $state<TunnelChange>();
	let savingTunnel = $state(false);
	$effect(() => {
		syncedTunnelValue = syncedTunnel?.assignment?.tunnelName;
	});

	function cancelTunnelChange() {
		pendingTunnelChange = undefined;
		syncedTunnelValue = syncedTunnel?.assignment?.tunnelName;
	}

	async function applyTunnelChange() {
		if (!syncedTunnel || !pendingTunnelChange) return;
		const change = pendingTunnelChange;
		savingTunnel = true;
		try {
			if (change.kind === 'clear') await syncedTunnel.clear();
			else if (change.kind === 'approve')
				await syncedTunnel.set(change.tunnelName, syncedTunnel.assignment?.currentURL);
			else await syncedTunnel.set(change.tunnelName);
		} finally {
			savingTunnel = false;
			cancelTunnelChange();
		}
	}

	let tunnelOptions = $derived.by(() => {
		const options = (tunnels ?? []).map((tunnel) => ({
			id: tunnel.id,
			label: tunnel.manifest.displayName?.trim() || tunnel.id
		}));
		const selectedTunnel = syncedTunnel
			? syncedTunnel.assignment?.tunnelName
			: (config as RemoteCatalogConfigAdmin).tunnelName;

		if (selectedTunnel && !options.some((option) => option.id === selectedTunnel)) {
			options.push({ id: selectedTunnel, label: selectedTunnel });
		}

		return options;
	});

	function usesSecretBindingSource(field: {
		secretBinding?: unknown;
		secretBindingSource?: string;
	}) {
		return Boolean(field.secretBinding) || field.secretBindingSource === 'secret';
	}

	let pendingOAuthLoss = $state<() => void>();
	// Runs action now, or after confirmation when it would turn off static OAuth that has stored credentials.
	function confirmOAuthLoss(action: () => void) {
		if (oauthCredentialsConfigured && (config as RemoteCatalogConfigAdmin).staticOAuthRequired) {
			pendingOAuthLoss = action;
		} else {
			action();
		}
	}

	function resetAdvanced() {
		if (injectObotHeaders !== undefined) {
			injectObotHeaders = [];
		}
		const catalogConfig = config as RemoteCatalogConfigAdmin;
		catalogConfig.hostname = undefined;
		catalogConfig.tunnelName = undefined;
		catalogConfig.urlTemplate = undefined;
		catalogConfig.localhostCallbackEnabled = undefined;
		catalogConfig.localhostCallbackPath = undefined;
		// Hidden headers are edited in another section, so they are not this reset's to clear.
		if (!hideHeaders) config.headers = [];
		catalogConfig.staticOAuthRequired = false;
		catalogConfig.fixedURL = catalogConfig.fixedURL ?? '';
		selectedType = 'fixedURL';
	}
</script>

{#snippet syncedTunnelPicker(synced: SyncedTunnelAssignment)}
	{@const assignment = synced.assignment}
	{@const disabled =
		!canEditSyncedTunnel || !synced.settable || synced.loading || tunnelsLoading || savingTunnel}
	<div
		class="flex flex-col gap-2"
		aria-busy={synced.loading || tunnelsLoading}
		{@attach (node) => {
			if (!synced.revealPending) return;
			synced.revealPending = false;
			node.scrollIntoView({ block: 'center' });
			node.querySelector<HTMLElement>('#remote-tunnel')?.focus();
		}}
	>
		<label id="remote-tunnel-label" for="remote-tunnel" class="text-sm font-light"
			>{m.mcps_catalog_remote_remote_tunnel()}</label
		>
		<Select
			id="remote-tunnel"
			ariaLabelledby="remote-tunnel-label"
			options={tunnelOptions}
			bind:selected={syncedTunnelValue}
			placeholder={tunnelsLoading
				? m.mcps_catalog_remote_remote_loading_tunnels()
				: m.mcps_catalog_remote_remote_no_tunnel()}
			{disabled}
			searchInDropdown={tunnelOptions.length > 8}
			onSelect={(option) => {
				const tunnelName = String(option.id);
				if (tunnelName === assignment?.tunnelName) return;
				pendingTunnelChange = { kind: 'set', tunnelName };
			}}
		/>
		<div class="flex flex-col gap-1 text-xs font-light">
			{#if synced.loading}
				<span class="text-muted-content flex items-center gap-1.5" role="status">
					<Loading class="size-3.5" />
				</span>
			{:else if synced.loadError}
				<p class="text-error" role="alert">
					{m.mcps_catalog_synced_tunnel_unavailable({ error: synced.loadError })}
				</p>
			{:else if !assignment}
				<p class="text-muted-content">{m.mcps_catalog_synced_tunnel_none()}</p>
			{:else if synced.urlChanged}
				<p class="text-warning">
					{m.mcps_catalog_synced_tunnel_url_changed({ url: assignment.currentURL })}
				</p>
			{:else if !assignment.valid}
				<p class="text-error">{assignment.reason}</p>
			{:else}
				<p class="text-muted-content">{m.mcps_catalog_synced_tunnel_valid()}</p>
			{/if}
			{#if synced.error}
				<p class="text-error" role="alert">{synced.error}</p>
			{/if}
			<p class="text-muted-content">{m.mcps_catalog_synced_tunnel_hint()}</p>
		</div>
		{#if canEditSyncedTunnel && assignment}
			<div class="flex flex-wrap gap-2">
				{#if synced.urlChanged && synced.settable}
					<button
						type="button"
						class="btn btn-primary btn-sm"
						disabled={savingTunnel}
						onclick={() =>
							(pendingTunnelChange = { kind: 'approve', tunnelName: assignment.tunnelName })}
					>
						{m.mcps_catalog_synced_tunnel_approve()}
					</button>
				{/if}
				<button
					type="button"
					class="btn btn-secondary btn-sm"
					disabled={savingTunnel}
					onclick={() => (pendingTunnelChange = { kind: 'clear' })}
				>
					{m.mcps_catalog_synced_tunnel_remove()}
				</button>
			</div>
		{/if}
	</div>
	<Confirm
		show={!!pendingTunnelChange}
		type="info"
		title={pendingTunnelChange?.kind === 'clear'
			? m.mcps_catalog_synced_tunnel_remove()
			: pendingTunnelChange?.kind === 'approve'
				? m.mcps_catalog_synced_tunnel_approve()
				: m.mcps_catalog_synced_tunnel_change()}
		msg={pendingTunnelChange?.kind === 'approve'
			? m.mcps_catalog_synced_tunnel_url_changed({ url: assignment?.currentURL ?? '' })
			: m.mcps_catalog_synced_tunnel_hint()}
		note={pendingTunnelChange?.kind === 'approve'
			? m.mcps_catalog_synced_tunnel_approve_note()
			: m.mcps_catalog_synced_tunnel_confirm_note()}
		submitText={pendingTunnelChange?.kind === 'clear'
			? m.mcps_catalog_synced_tunnel_remove()
			: pendingTunnelChange?.kind === 'approve'
				? m.mcps_catalog_synced_tunnel_approve()
				: m.mcps_catalog_synced_tunnel_change()}
		loading={savingTunnel}
		onsuccess={applyTunnelChange}
		oncancel={cancelTunnelChange}
	/>
{/snippet}

{#snippet remoteHeaders(showUrlTemplateHelp: boolean)}
	<div id={CATALOG_SERVER_FIELD_IDS.remoteHeaders} class="flex w-full flex-col gap-8" in:slide>
		<div
			class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-4 rounded-lg border border-transparent p-4 shadow-sm"
		>
			<h4 class="text-sm font-semibold">{m.mcps_servers_headers()}</h4>
			<p class="text-muted-content text-xs font-light">
				{#if showUrlTemplateHelp}
					{m.mcps_catalog_remote_remote_headers_description_template()}
				{:else}
					{m.mcps_catalog_remote_remote_headers_description()}
				{/if}
			</p>
			{#if config.headers}
				{#each config.headers as header, i (i)}
					{@const missingKey = showRequired?.headers && !header.key.trim()}
					{#if secretBindingTargets !== undefined || !hasSecretBinding(header)}
						<div
							class="dark:border-base-400 bg-base-300 flex w-full items-center gap-4 rounded-lg border border-transparent p-4"
						>
							<div class="flex w-full flex-col gap-4">
								<div class="flex w-full flex-col gap-1">
									<Label
										title={m.mcps_field_key()}
										forInput={`header-key-${i}`}
										required
										showError={missingKey}
									/>
									<input
										id={`header-key-${i}`}
										class="text-input-filled bg-base-100 w-full shadow-none"
										class:error={missingKey}
										aria-invalid={missingKey}
										bind:value={config.headers[i].key}
										placeholder={m.mcps_example({ example: 'CUSTOM_HEADER_KEY' })}
										disabled={readonly}
									/>
								</div>
								<div class="flex w-full flex-col gap-1">
									{#if variant === 'catalog'}
										<label for={`header-value-type-${i}`} class="text-sm font-light"
											>{m.core_col_value()}</label
										>
										<Select
											classes={{
												root: 'flex grow'
											}}
											options={[
												{ label: m.mcps_fieldset_static(), id: 'static' },
												{ label: m.mcps_fieldset_user_supplied(), id: 'user_supplied' },
												{ label: m.mcps_options_title(), id: 'options' }
											]}
											selected={config.headers[i].options
												? 'options'
												: config.headers[i].required
													? 'user_supplied'
													: 'static'}
											onSelect={(option) => {
												if (!config.headers?.[i]) return;
												if (option.id === 'user_supplied') {
													config.headers[i].required = true;
												} else {
													config.headers[i].required = false;
													config.headers[i].name = '';
													config.headers[i].description = '';
													config.headers[i].sensitive = false;
												}
												config.headers[i].value = '';

												if (option.id === 'options') {
													if (!config.headers[i].options) {
														config.headers[i].options = [{ name: '', value: '', description: '' }];
													}
												} else {
													config.headers[i].options = undefined;
												}
											}}
											id={`header-value-type-${i}`}
										/>
									{/if}
								</div>
								{#if config.headers[i].options}
									<CustomConfigurationOptions
										bind:data={config.headers[i]}
										id={`header-options-${i}`}
										{readonly}
										showRequired={showRequired?.headers}
										showInvalid={showInvalid?.headers}
									/>
								{/if}
								{#if config.headers[i].required}
									<div class="flex w-full flex-col gap-1">
										<label for={`header-name-${i}`} class="text-sm font-light"
											>{m.core_name()}</label
										>
										<input
											id={`header-name-${i}`}
											class="text-input-filled bg-base-100 w-full shadow-none"
											bind:value={config.headers[i].name}
											disabled={readonly}
										/>
									</div>
									<div class="flex w-full flex-col gap-1">
										<label for={`header-description-${i}`} class="text-sm font-light"
											>{m.core_description()}</label
										>
										<input
											id={`header-description-${i}`}
											class="text-input-filled bg-base-100 w-full shadow-none"
											bind:value={config.headers[i].description}
											disabled={readonly}
										/>
									</div>
									<div class="flex w-full flex-col gap-1">
										<label
											for={`header-prefix-${i}`}
											class="flex items-center gap-1 text-sm font-light"
										>
											{m.mcps_value_prefix()}
											<InfoTooltip
												text={m.mcps_catalog_remote_remote_value_prefix_tooltip()}
												popoverWidth="lg"
											/>
										</label>
										<input
											id={`header-prefix-${i}`}
											class="text-input-filled bg-base-100 w-full shadow-none"
											bind:value={config.headers[i].prefix}
											disabled={readonly}
										/>
									</div>
									<Toggle
										classes={{ label: 'text-sm text-inherit' }}
										disabled={readonly}
										label={m.mcps_field_sensitive()}
										labelInline
										checked={!!header.sensitive}
										onChange={(checked) => {
											if (config.headers?.[i]) {
												config.headers[i].sensitive = checked;
											}
										}}
									/>
								{:else}
									{#if secretBindingTargets && !version.current.hideK8sDetails}
										<SecretBindingPicker
											classes={{
												input: 'bg-base-100 dark:bg-base-200'
											}}
											bind:field={config.headers[i]}
											targets={secretBindingTargets}
											{readonly}
										/>
									{/if}
									{#if !usesSecretBindingSource(config.headers[i])}
										<div class="flex flex-col gap-2">
											{#if variant === 'server'}
												<label for={`header-description-${i}`} class="text-sm font-light"
													>{m.core_col_value()}</label
												>
											{/if}
											<input
												id={`header-description-${i}`}
												class="text-input-filled bg-base-100 w-full shadow-none"
												bind:value={config.headers[i].value}
												disabled={readonly}
											/>
										</div>
									{/if}
								{/if}
							</div>

							{#if !readonly}
								<IconButton
									variant="danger2"
									onclick={() => {
										config.headers?.splice(i, 1);
									}}
									tooltip={{ text: m.mcps_catalog_remote_remote_delete_header() }}
								>
									<Trash2 class="size-4" />
								</IconButton>
							{/if}
						</div>
					{/if}
				{/each}
			{/if}
			{#if !readonly}
				<div class="flex justify-end">
					<button
						type="button"
						class="btn btn-secondary btn-sm flex items-center gap-1"
						onclick={() => {
							if (!config.headers) {
								config.headers = [];
							}
							config.headers?.push({
								key: '',
								description: '',
								name: '',
								value: '',
								required: false,
								sensitive: false,
								file: false
							});
						}}
					>
						<Plus class="size-4" />
						{m.mcps_config_usage_header()}
					</button>
				</div>
			{/if}
		</div>
	</div>
{/snippet}

{#if variant === 'server'}
	{@const serverConfig = config as RemoteRuntimeConfigAdmin}
	<div
		id={CATALOG_SERVER_FIELD_IDS.remoteURL}
		class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-6 rounded-lg border border-transparent p-4 shadow-sm"
		in:fade={{ duration: 200 }}
	>
		<h4 class="text-sm font-semibold">{m.mcps_catalog_remote_remote_runtime_title()}</h4>
		<div class="flex flex-col gap-2">
			<label
				for="multi-user-remote-url"
				class={twMerge('w-24 text-sm font-light', showRequired?.url && 'error')}>URL</label
			>
			<input
				id="multi-user-remote-url"
				class={twMerge(
					'text-input-filled dark:bg-base-100 flex grow',
					showRequired?.url && 'error'
				)}
				bind:value={serverConfig.url}
				disabled={readonly}
				placeholder={m.mcps_example({ example: 'https://api.example.com/mcp' })}
				oninput={() => {
					onFieldChange?.('url');
				}}
				{...runtimeInvalidAttrs(showRequired?.url, 'multi-user-remote-url')}
			/>
			<FieldError
				id="multi-user-remote-url"
				message={showRequired?.url ? m.core_value_required({ field: 'URL' }) : undefined}
			/>
		</div>

		{@render children?.()}
	</div>
	{#if !hideHeaders}
		{@render remoteHeaders(false)}
	{/if}
	{@render afterHeaders?.()}
{:else if !showAdvanced}
	{@const remoteConfig = config as RemoteCatalogConfigAdmin}
	<!-- For catalog entries, show simple fixed URL when not in advanced mode -->
	<div
		id={CATALOG_SERVER_FIELD_IDS.remoteURL}
		class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-6 rounded-lg border border-transparent p-4 shadow-sm"
		in:fade={{ duration: 200 }}
	>
		<div class="flex flex-col gap-2">
			<label
				for="basic-url"
				class={twMerge('w-24 text-sm font-light', showRequired?.fixedURL && 'error')}>URL</label
			>
			<input
				id="basic-url"
				class={twMerge(
					'text-input-filled dark:bg-base-100 flex grow',
					showRequired?.fixedURL && 'error'
				)}
				aria-required="true"
				bind:value={remoteConfig.fixedURL}
				disabled={readonly || showAdvanced}
				{...runtimeInvalidAttrs(showRequired?.fixedURL, 'basic-url')}
			/>
			<FieldError
				id="basic-url"
				message={showRequired?.fixedURL ? m.core_value_required({ field: 'URL' }) : undefined}
			/>
		</div>

		{@render children?.()}
	</div>
{:else if showAdvanced}
	<div class="flex w-full flex-col gap-8" in:slide>
		<div
			id={CATALOG_SERVER_FIELD_IDS.remoteConnection}
			class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-4 rounded-lg border border-transparent p-4 shadow-sm"
		>
			<div class="flex items-center gap-4 {readonly ? 'hidden' : ''}">
				<label for="remote-type" class="shrink-0 text-sm font-light"
					>{m.mcps_catalog_remote_remote_restrict_connections()}</label
				>
				<Select
					classes={{
						root: 'flex grow'
					}}
					options={[
						{ label: m.mcps_catalog_remote_remote_exact_url(), id: 'fixedURL' },
						...(!disableHostnameOption ? [{ label: m.core_col_hostname(), id: 'hostname' }] : []),
						{ label: m.mcps_catalog_remote_remote_url_template(), id: 'urlTemplate' }
					]}
					selected={selectedType}
					onSelect={(option) => {
						const catalogConfig = config as RemoteCatalogConfigAdmin;
						if (option.id === 'fixedURL') {
							catalogConfig.hostname = undefined;
							catalogConfig.urlTemplate = undefined;
							selectedType = 'fixedURL';
							catalogConfig.fixedURL = '';
						} else if (option.id === 'hostname') {
							catalogConfig.fixedURL = undefined;
							catalogConfig.urlTemplate = undefined;
							catalogConfig.hostname = '';
							selectedType = 'hostname';
						} else if (option.id === 'urlTemplate') {
							catalogConfig.fixedURL = undefined;
							catalogConfig.hostname = undefined;
							catalogConfig.tunnelName = undefined;
							catalogConfig.urlTemplate = '';
							selectedType = 'urlTemplate';
						}
					}}
				/>
			</div>
			{#if selectedType === 'fixedURL' && typeof (config as RemoteCatalogConfigAdmin).fixedURL !== 'undefined'}
				{@const remoteConfig = config as RemoteCatalogConfigAdmin}
				<div class="flex flex-col gap-2">
					<label
						for="remote-url"
						class={twMerge('min-w-18 text-sm font-light', showRequired?.fixedURL && 'error')}
						>{m.mcps_catalog_remote_remote_exact_url()}</label
					>
					<input
						class={twMerge(
							'text-input-filled dark:bg-base-100 flex grow',
							showRequired?.fixedURL && 'error'
						)}
						bind:value={remoteConfig.fixedURL}
						disabled={readonly}
						placeholder={m.mcps_example({ example: 'https://custom.mcpserver.example.com/go/to' })}
						oninput={() => {
							onFieldChange?.('fixedURL');
						}}
						aria-required="true"
						id="remote-url"
						{...runtimeInvalidAttrs(showRequired?.fixedURL, 'remote-url')}
					/>
					<FieldError
						id="remote-url"
						message={showRequired?.fixedURL
							? m.core_value_required({ field: m.mcps_catalog_remote_remote_exact_url() })
							: undefined}
					/>
				</div>
			{:else if selectedType === 'hostname' && typeof (config as RemoteCatalogConfigAdmin).hostname !== 'undefined'}
				{@const remoteConfig = config as RemoteCatalogConfigAdmin}
				<div class="flex items-baseline gap-2">
					<label
						for="remote-hostname"
						class={twMerge('min-w-18 text-sm font-light', showRequired?.hostname && 'error')}
						>{m.core_col_hostname()}</label
					>
					<div class="flex grow flex-col gap-1">
						<input
							class={twMerge(
								'text-input-filled dark:bg-base-100 flex grow',
								showRequired?.hostname && 'error'
							)}
							bind:value={remoteConfig.hostname}
							disabled={readonly}
							placeholder={m.mcps_example({ example: 'mycustomdomain' })}
							oninput={() => {
								onFieldChange?.('hostname');
							}}
							aria-required="true"
							id="remote-hostname"
							{...runtimeInvalidAttrs(showRequired?.hostname, 'remote-hostname')}
						/>
						<FieldError
							id="remote-hostname"
							message={showRequired?.hostname
								? m.core_value_required({ field: m.core_col_hostname() })
								: undefined}
						/>
					</div>
				</div>
			{:else if selectedType === 'urlTemplate' && typeof (config as RemoteCatalogConfigAdmin).urlTemplate !== 'undefined'}
				{@const remoteConfig = config as RemoteCatalogConfigAdmin}
				<div class="flex flex-col gap-4">
					<div class="flex flex-col gap-2">
						<label
							for="remote-url-template"
							class={twMerge(
								'shrink-0 min-w-18 text-sm font-light',
								showRequired?.urlTemplate && 'error'
							)}>{m.mcps_catalog_remote_remote_url_template()}</label
						>
						<input
							class={twMerge(
								'text-input-filled dark:bg-base-100 flex grow',
								showRequired?.urlTemplate && 'error'
							)}
							bind:value={remoteConfig.urlTemplate}
							disabled={readonly}
							placeholder={m.mcps_example({
								example: 'https://' + '$' + '{API_HOST}/api/' + '$' + '{VERSION}/endpoint'
							})}
							oninput={() => {
								onFieldChange?.('urlTemplate');
							}}
							aria-required="true"
							id="remote-url-template"
							{...runtimeInvalidAttrs(showRequired?.urlTemplate, 'remote-url-template')}
						/>
						<FieldError
							id="remote-url-template"
							message={showRequired?.urlTemplate
								? m.core_value_required({ field: m.mcps_catalog_remote_remote_url_template() })
								: undefined}
						/>
					</div>

					<!-- Info message about header interpolation -->
					<div class="notification-info p-3 text-sm font-light">
						<div class="flex items-start gap-3">
							<Info class="mt-0.5 size-5 shrink-0" />
							<div class="flex flex-col gap-1">
								<p class="font-semibold">{m.mcps_catalog_remote_remote_variable_interpolation()}</p>
								<p>
									{m.mcps_catalog_remote_remote_interpolation_prefix()}<code
										class="rounded bg-base-300 px-1 py-0.5">${'{VARIABLE_NAME}'}</code
									>{m.mcps_catalog_remote_remote_interpolation_suffix()}
								</p>
								<p class="text-xs">
									{m.mcps_catalog_remote_remote_example_label()}
									<code class="rounded bg-base-300 px-1 py-0.5 text-xs"
										>https://${'{WORKSPACE_URL}'}/api/2.0/mcp/genie/${'{SPACE_ID}'}</code
									>
								</p>
							</div>
						</div>
					</div>

					<div class="notification-alert p-3 text-sm font-light">
						<div class="flex items-start gap-3">
							<TriangleAlert class="mt-0.5 size-5 shrink-0" />
							<div class="flex flex-col gap-1">
								<p class="font-semibold">{m.mcps_catalog_remote_remote_urls_not_secret()}</p>
								<p>
									{m.mcps_catalog_remote_remote_sensitive_warning_prefix()}<code
										>Authorization: Bearer &lt;token&gt;</code
									>{m.mcps_catalog_remote_remote_sensitive_warning_suffix()}
								</p>
							</div>
						</div>
					</div>
				</div>
			{/if}

			{#if syncedTunnel && (tunnels !== undefined || tunnelsLoading)}
				{@render syncedTunnelPicker(syncedTunnel)}
			{:else if tunnels !== undefined || tunnelsLoading}
				{@const remoteConfig = config as RemoteCatalogConfigAdmin}
				<div class="flex flex-col gap-2" aria-busy={tunnelsLoading}>
					<label id="remote-tunnel-label" for="remote-tunnel" class="text-sm font-light"
						>{m.mcps_catalog_remote_remote_tunnel()}</label
					>
					<Select
						id="remote-tunnel"
						ariaLabelledby="remote-tunnel-label"
						options={tunnelOptions}
						selected={remoteConfig.tunnelName}
						placeholder={tunnelsLoading
							? m.mcps_catalog_remote_remote_loading_tunnels()
							: m.mcps_catalog_remote_remote_no_tunnel()}
						disabled={readonly || tunnelsLoading || selectedType === 'urlTemplate'}
						searchInDropdown={tunnelOptions.length > 8}
						onSelect={(option) => {
							remoteConfig.tunnelName = String(option.id);
						}}
						onClear={!readonly && !tunnelsLoading && selectedType !== 'urlTemplate'
							? () => {
									remoteConfig.tunnelName = undefined;
								}
							: undefined}
					/>
					<p class="text-muted-content text-xs font-light">
						{#if tunnelsLoading}
							<span class="flex items-center gap-1.5" role="status">
								<Loading class="size-3.5" />
								{m.mcps_catalog_remote_remote_loading_mcp_tunnels()}
							</span>
						{:else if selectedType === 'urlTemplate'}
							{m.mcps_catalog_remote_remote_tunnels_unsupported()}
						{:else if tunnelOptions.length === 0}
							{m.mcps_catalog_remote_remote_no_tunnels()}
						{:else}
							{m.mcps_catalog_remote_remote_tunnel_hint()}
						{/if}
					</p>
				</div>
			{/if}

			{@render children?.()}
		</div>
	</div>
	{#if !hideHeaders}
		{@render remoteHeaders(selectedType === 'urlTemplate')}
	{/if}
	{@render afterHeaders?.()}
	<!-- Static OAuth Configuration -->
	{#if config && !disableStaticOAuth}
		{@const remoteConfig = config as RemoteCatalogConfigAdmin}
		<div
			id={CATALOG_SERVER_FIELD_IDS.remoteStaticOAuth}
			class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-4 rounded-lg border border-transparent p-4 shadow-sm"
		>
			<div class="flex justify-between">
				<button
					type="button"
					class="flex grow cursor-pointer flex-col gap-1 text-left"
					disabled={readonly}
					onclick={() => {
						if (readonly) return;
						if (remoteConfig.staticOAuthRequired) {
							confirmOAuthLoss(() => (remoteConfig.staticOAuthRequired = false));
						} else {
							remoteConfig.staticOAuthRequired = true;
						}
					}}
				>
					<div class="flex items-center gap-1">
						<h4
							class={twMerge(
								'text-sm font-semibold',
								!remoteConfig.staticOAuthRequired && 'opacity-50'
							)}
						>
							{m.mcps_catalog_remote_remote_static_oauth()}
						</h4>
					</div>
					<p class="text-muted-content text-xs font-light">
						{m.mcps_catalog_remote_remote_static_oauth_description()}
					</p>
				</button>
				<div class="flex self-start">
					<Toggle
						classes={{ label: 'text-sm text-inherit' }}
						disabled={readonly}
						label={remoteConfig.staticOAuthRequired
							? m.mcps_catalog_remote_remote_disable_static_oauth()
							: m.mcps_catalog_remote_remote_enable_static_oauth()}
						checked={!!remoteConfig.staticOAuthRequired}
						onChange={(checked) => {
							if (checked) {
								remoteConfig.staticOAuthRequired = true;
							} else {
								confirmOAuthLoss(() => (remoteConfig.staticOAuthRequired = false));
							}
						}}
					/>
				</div>
			</div>

			{#if remoteConfig.staticOAuthRequired}
				<div in:slide={{ axis: 'y' }} class="flex flex-col gap-4">
					{#if isNewEntry}
						<div class="notification-info p-3 text-sm font-light">
							<div class="flex items-start gap-3">
								<Info class="mt-0.5 size-5 shrink-0" />
								<p>{m.mcps_catalog_remote_remote_oauth_after_saving()}</p>
							</div>
						</div>
					{:else if onConfigureOAuth}
						<button
							class="btn btn-secondary flex w-fit items-center gap-2 text-sm"
							onclick={onConfigureOAuth}
							disabled={!canConfigureOAuthCredentials}
							type="button"
						>
							<Settings class="size-4" />
							{m.mcps_catalog_configure_oauth_credentials()}
						</button>
					{/if}
				</div>
			{/if}
		</div>
	{/if}
{/if}

{#if showAdvanced}
	<LocalhostCallbackForm bind:config {readonly} />
	{#if injectObotHeaders !== undefined}
		<InjectObotHeaders bind:selected={injectObotHeaders} {readonly} />
	{/if}
{/if}

<button
	id={CATALOG_SERVER_FIELD_IDS.remoteAdvancedBtn}
	type="button"
	class="btn btn-text self-start pl-0"
	onclick={() => {
		if (showAdvanced && canResetAdvanced) {
			confirmOAuthLoss(() => {
				resetAdvanced();
				showAdvanced = false;
			});
		} else {
			showAdvanced = !showAdvanced;
		}
	}}
>
	{showAdvanced
		? canResetAdvanced
			? m.mcps_catalog_remote_reset_advanced()
			: m.mcps_catalog_remote_hide_advanced()
		: m.mcps_catalog_remote_remote_advanced()}
</button>

<Confirm
	show={Boolean(pendingOAuthLoss)}
	type="info"
	title={m.mcps_catalog_remote_remote_oauth_credentials_loss_title()}
	msg={m.mcps_catalog_remote_remote_oauth_credentials_loss_msg()}
	note={m.mcps_catalog_remote_remote_oauth_credentials_loss_note()}
	submitText={m.mcps_catalog_remote_remote_oauth_credentials_loss_confirm()}
	onsuccess={() => {
		pendingOAuthLoss?.();
		pendingOAuthLoss = undefined;
	}}
	oncancel={() => (pendingOAuthLoss = undefined)}
/>
