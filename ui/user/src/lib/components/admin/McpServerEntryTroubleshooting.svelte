<script lang="ts">
	import { m } from '$lib/i18n';
	import {
		AdminService,
		type MCPCatalogEntry,
		type MCPCatalogServer,
		type OAuthDebuggerTarget
	} from '$lib/services';
	import { getTemporaryInstanceBody, getTemporaryInstanceForm } from '$lib/services/user/mcp';
	import { profile } from '$lib/stores';
	import CatalogConfigureForm, { type LaunchFormData } from '../mcp/CatalogConfigureForm.svelte';
	import DebugOauthFlow from '../mcp/oauth/DebugOauthFlow.svelte';
	import { slide } from 'svelte/transition';

	interface Props {
		entry?: MCPCatalogEntry | MCPCatalogServer;
		server?: MCPCatalogServer;
		id?: string;
		entity?: 'workspace' | 'catalog';
	}

	let { entry, server: restrictedSingleDeployment, id, entity = 'catalog' }: Props = $props();

	let isAdminReadonly = $derived(profile.current?.isAdminReadonly?.());

	// The configuration stays in memory only: it is sent with every debugger step and never stored.
	let configDialog = $state<ReturnType<typeof CatalogConfigureForm>>();
	let configureForm = $state<LaunchFormData>();
	let needsForm = $state(false);
	let starting = $state(false);
	let target = $state<OAuthDebuggerTarget>();
	// Bumped on every start so the debugger restarts from the new configuration.
	let run = $state(0);

	function handleStart() {
		if (!entry) return;
		({ form: configureForm, needsForm } = getTemporaryInstanceForm(entry.manifest));
		if (needsForm) {
			configDialog?.open();
		} else {
			startDebugging();
		}
	}

	async function startDebugging() {
		if (!entry || !id) return;
		const path = AdminService.oauthDebuggerEntryPath(entity, id, entry.id);
		const body = getTemporaryInstanceBody(configureForm);
		starting = true;
		try {
			const oauthMetadata = await AdminService.discoverOAuthDebuggerEntryMetadata(path, body, {
				dontLogErrors: true
			});
			target = { path, body, oauthMetadata };
		} catch (err) {
			target = {
				path,
				body,
				oauthMetadataError: err instanceof Error ? err.message : m.mcps_unknown_error()
			};
		} finally {
			starting = false;
			run++;
			configDialog?.close();
		}
	}
</script>

{#if entry && 'isCatalogEntry' in entry && !restrictedSingleDeployment}
	{#if entry?.manifest.runtime === 'remote'}
		<div class="paper">
			<h1 class="text-lg font-semibold">{m.mcps_servers_debug_oauth_flow()}</h1>

			<div class="notification-info flex items-center gap-2">
				<p class="text-xs">{m.mcps_servers_debug_oauth_explainer()}</p>
			</div>

			{#if isAdminReadonly}
				<p class="text-muted-content text-sm">{m.mcps_servers_debug_oauth_readonly()}</p>
			{:else if target}
				<div class="flex justify-end">
					<button
						class="btn btn-secondary text-sm"
						disabled={starting}
						onclick={() => (needsForm ? configDialog?.open() : startDebugging())}
					>
						{m.mcps_servers_debug_oauth_change_configuration()}
					</button>
				</div>
				{#key run}
					<div
						in:slide={{ axis: 'y', duration: 150 }}
						class="bg-base-200 dark:bg-base-100 shadow-inner p-2 rounded-md"
					>
						<div class="flex flex-col bg-base-100 dark:bg-base-300 rounded-md pt-4">
							<DebugOauthFlow {target} />
						</div>
					</div>
				{/key}
			{:else}
				<div>
					<button class="btn btn-primary text-sm" disabled={starting} onclick={handleStart}>
						{m.mcps_servers_debug_oauth_start()}
					</button>
				</div>
			{/if}
		</div>

		<CatalogConfigureForm
			bind:this={configDialog}
			bind:form={configureForm}
			icon={entry.manifest.icon}
			name={entry.manifest.name}
			onSave={startDebugging}
			submitText={m.mcps_servers_debug_oauth_start()}
			loading={starting}
			isNew={false}
		/>
	{/if}
{:else if (entry && !('isCatalogEntry' in entry)) || restrictedSingleDeployment}
	{@const mcpServer = restrictedSingleDeployment ?? (entry as MCPCatalogServer)}
	{#if mcpServer?.manifest.runtime === 'remote'}
		<div class="flex flex-col bg-base-100 dark:bg-base-300 rounded-md pt-4">
			<h1 class="text-lg font-semibold px-4 pb-2">{m.mcps_servers_debug_oauth_flow()}</h1>
			<DebugOauthFlow
				target={{
					path: AdminService.oauthDebuggerPath(mcpServer),
					oauthMetadata: mcpServer.oauthMetadata
				}}
			/>
		</div>
	{/if}
{/if}
