<script lang="ts">
	import { CATALOG_SERVER_FIELD_IDS } from '$lib/constants';
	import type { RuntimeFormData } from '$lib/services';
	import { profile, version } from '$lib/stores';
	import type { FieldProps, FieldView } from '../form/defineForm';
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
	import { getCatalogFormContext } from './catalogFormContext';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { root, validation, readonly }: Props = $props();

	let data = $derived(root as RuntimeFormData);
	const ctx = getCatalogFormContext();

	const flagKeys = [
		'package',
		'image',
		'port',
		'path',
		'startupTimeoutSeconds',
		'url',
		'fixedURL',
		'hostname',
		'urlTemplate',
		'headers',
		'env',
		'openAPIBaseURL'
	] as const;

	let showRequired = $derived(
		Object.fromEntries(flagKeys.filter((key) => validation.has(key)).map((key) => [key, true]))
	);
	let showInvalid = $derived({
		headers: validation.has('headersInvalid'),
		env: validation.has('envInvalid'),
		openAPIBaseURL: validation.has('openAPIBaseURL')
	});
</script>

<div class="contents">
	{#if ctx.type !== 'openapi'}
		<RuntimeSelector
			bind:runtime={data.runtime}
			serverType={ctx.type === 'multi' && ctx.entry?.manifest.runtime === 'remote'
				? 'remote'
				: ctx.type}
			{readonly}
			onRuntimeChange={ctx.handleRuntimeChange}
		/>
	{/if}

	<div class="flex flex-col gap-8" id={CATALOG_SERVER_FIELD_IDS.runtimeConfiguration}>
		{#if data.runtime === 'npx' && data.npxConfig}
			<NpxRuntimeForm
				bind:config={data.npxConfig}
				showEgressDomains={ctx.showEgressDomains}
				defaultDenyAllEgress={ctx.defaultDenyAllEgress}
				bind:startupTimeoutSeconds={data.startupTimeoutSeconds}
				{readonly}
				{showRequired}
			/>
		{:else if data.runtime === 'uvx' && data.uvxConfig}
			<UvxRuntimeForm
				bind:config={data.uvxConfig}
				showEgressDomains={ctx.showEgressDomains}
				defaultDenyAllEgress={ctx.defaultDenyAllEgress}
				bind:startupTimeoutSeconds={data.startupTimeoutSeconds}
				{readonly}
				{showRequired}
			/>
		{:else if data.runtime === 'containerized' && data.containerizedConfig}
			<ContainerizedRuntimeForm
				bind:config={data.containerizedConfig}
				bind:injectObotHeaders={data.injectObotHeaders}
				showEgressDomains={ctx.showEgressDomains}
				defaultDenyAllEgress={ctx.defaultDenyAllEgress}
				bind:startupTimeoutSeconds={data.startupTimeoutSeconds}
				{readonly}
				{showRequired}
			/>
		{:else if data.runtime === 'openapi' && data.openAPIConfig && ctx.id}
			<OpenAPIConfiguration
				bind:config={data.openAPIConfig}
				onEditingChange={ctx.setOpenAPIImporting}
				showEgressDomains={ctx.showEgressDomains}
				defaultDenyAllEgress={ctx.defaultDenyAllEgress}
				imported={ctx.openAPIImported}
				importedBaseURL={ctx.importedBaseURL}
				destinationValidation={ctx.destinationValidation}
				overrideValidation={ctx.overrideValidation}
				{readonly}
				current={{
					name: data.name,
					description: data.description,
					shortDescription: data.shortDescription,
					icon: data.icon
				}}
				onComplete={ctx.completeOpenAPIImport}
				onBaseURLChange={() => ctx.clearBaseURLError(validation)}
				showBaseURLError={validation.has('openAPIBaseURL')}
			/>
		{:else if data.runtime === 'remote' && ctx.type === 'multi' && data.remoteServerConfig}
			<RemoteRuntimeForm
				bind:config={data.remoteServerConfig}
				bind:injectObotHeaders={data.injectObotHeaders}
				variant="server"
				{readonly}
				{showRequired}
				{showInvalid}
				isNewEntry={ctx.isNewEntry}
				onConfigureOAuth={ctx.onConfigureOAuth}
				canConfigureOAuthCredentials={ctx.canConfigureOAuthCredentials}
				secretBindingTargets={ctx.editableSecretBindingTargets}
			>
				{#snippet afterHeaders()}
					{#if ctx.secretBoundHeaders.length > 0}
						<CustomConfigurationForm
							bind:config={data.env}
							{readonly}
							serverUserType={data.serverUserType}
							secretBoundHeaders={ctx.secretBoundHeaders}
							showRequired={validation.has('env')}
							showInvalid={validation.has('envInvalid')}
						/>
					{/if}
				{/snippet}
			</RemoteRuntimeForm>
		{:else if data.runtime === 'remote' && data.remoteConfig}
			<RemoteRuntimeForm
				bind:config={data.remoteConfig}
				bind:injectObotHeaders={data.injectObotHeaders}
				hideHeaders={ctx.type !== 'multi'}
				tunnels={ctx.canConfigureTunnels ? ctx.mcpTunnels : undefined}
				tunnelsLoading={ctx.canConfigureTunnels && ctx.mcpTunnels === undefined}
				syncedTunnel={ctx.syncedTunnel}
				canEditSyncedTunnel={!!profile.current.isAdmin?.()}
				{readonly}
				{showRequired}
				{showInvalid}
				isNewEntry={ctx.isNewEntry}
				onConfigureOAuth={ctx.onConfigureOAuth}
				canConfigureOAuthCredentials={ctx.canConfigureOAuthCredentials}
				oauthCredentialsConfigured={ctx.oauthCredentialsConfigured}
			/>
		{/if}
	</div>

	{#if version.current.engine === 'kubernetes' && data.runtime !== 'remote' && data.resources}
		<ResourceRuntimeForm
			bind:config={data.resources}
			{readonly}
			defaultResources={ctx.mcpResourceDefaults}
		/>
	{/if}

	{#if ctx.type !== 'multi'}
		<CatalogConfigurationForm
			bind:config={data.config}
			headersOnly={data.runtime === 'openapi'}
			hasDuplicateKeys={data.runtime === 'openapi' && ctx.hasDuplicateConfigKeys()}
			{readonly}
			secretBindingTargets={ctx.editableSecretBindingTargets}
			showRequired={validation.has('env')}
			showInvalid={validation.has('envInvalid')}
		/>
	{:else if data.runtime !== 'remote'}
		<CustomConfigurationForm
			bind:config={data.env}
			{readonly}
			serverUserType={data.serverUserType}
			secretBoundHeaders={ctx.secretBoundHeaders}
			secretBindingTargets={ctx.editableSecretBindingTargets}
			showRequired={validation.has('env')}
			showInvalid={validation.has('envInvalid')}
		/>
	{/if}

	{#if ctx.type === 'multi' && data.multiUserConfig}
		<MultiUserHeadersForm bind:headers={data.multiUserConfig.userDefinedHeaders} {readonly} />
	{/if}
</div>
