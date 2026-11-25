<script lang="ts" module>
	export type AgentAuthScopeDraft = {
		name: string;
		description: string;
		expiresAt: Date | null;
		serverIds: string[];
		canAccessLLMProxy: boolean;
		canAccessSkills: boolean;
		canAccessDeviceScans: boolean;
	};
</script>

<script lang="ts">
	import Search from '$lib/components/Search.svelte';
	import FieldError from '$lib/components/form/FieldError.svelte';
	import RequiredMark from '$lib/components/form/RequiredMark.svelte';
	import McpDeprecatedNotice from '$lib/components/mcp/McpDeprecatedNotice.svelte';
	import { m } from '$lib/i18n';
	import { stripMarkdownToText } from '$lib/markdown';
	import { UserService, type VMCP } from '$lib/services';
	import { compileAvailableMcpServers, getMCPDisplayName } from '$lib/services/user/mcp';
	import { notifications, mcpServersAndEntries } from '$lib/stores';
	import type { FieldProps, FieldView } from '../form/defineForm';
	import { Check, Server } from '@lucide/svelte';
	import { onMount } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { root, validation }: Props = $props();

	let draft = $derived(root as AgentAuthScopeDraft);
	let search = $state('');
	let vmcps = $state<VMCP[]>([]);

	onMount(() => {
		UserService.listVMCPs({ minimal: true })
			.then((items) => (vmcps = items))
			.catch(() => notifications.add(m.identity_access_api_keys_failed_to_load_vmcps()));
	});

	let mcpServers = $derived([
		...compileAvailableMcpServers(
			mcpServersAndEntries.current.servers,
			mcpServersAndEntries.current.userConfiguredServers
		).map((server) => ({
			id: server.id,
			name: getMCPDisplayName(server),
			description: server.manifest.description,
			icon: server.manifest.icon,
			legacy: server
		})),
		...vmcps.map((vmcp) => ({
			id: vmcp.id,
			name: vmcp.displayName || vmcp.id,
			description: vmcp.description,
			icon: vmcp.icon,
			legacy: undefined
		}))
	]);

	const allServersOption = {
		id: '*',
		name: m.identity_access_api_keys_all_mcp_servers(),
		description: m.identity_access_api_keys_all_mcp_servers_description(),
		icon: '',
		legacy: undefined
	};

	let filteredServers = $derived.by(() => {
		const searchLower = search.toLowerCase();
		const servers = search
			? mcpServers.filter((server) => server.name.toLowerCase().includes(searchLower))
			: mcpServers;
		const allServersMatches = !search || allServersOption.name.toLowerCase().includes(searchLower);
		return allServersMatches ? [allServersOption, ...servers] : servers;
	});
	function selected(serverId: string) {
		return draft.serverIds.includes(serverId);
	}

	function toggleServer(serverId: string) {
		if (selected(serverId)) {
			draft.serverIds = draft.serverIds.filter((id) => id !== serverId);
		} else if (serverId === '*') {
			draft.serverIds = ['*'];
		} else {
			draft.serverIds = [...draft.serverIds.filter((id) => id !== '*'), serverId];
		}
		validation.root?.dispatchEvent(new Event('change', { bubbles: true }));
	}
</script>

<section class="paper gap-6 p-4">
	<div class="flex flex-wrap items-baseline gap-2">
		<span class="text-lg font-semibold" class:text-error={validation.has('serverIds')}>
			{m.identity_access_api_keys_mcp_servers()}
			<RequiredMark invalid={validation.has('serverIds')} textMessage={m.core_required_sr()} />
		</span>
		<FieldError id="agent-auth-scope-servers" message={validation.message('serverIds')} />
	</div>
	<p class="input-description">
		{m.identity_access_api_keys_select_servers_for_identity()}
		{#if draft.serverIds.length > 0}
			<span class="italic">
				({#if selected('*')}{m.identity_access_api_keys_all_selected()}{:else}{m.core_n_selected({
						count: draft.serverIds.length
					})}{/if})
			</span>
		{/if}
	</p>

	<Search
		class="text-input-filled"
		onChange={(value) => (search = value)}
		value={search}
		placeholder={m.identity_access_api_keys_search_servers_placeholder()}
	/>

	<div
		class={twMerge(
			'bg-base-200 default-scrollbar-thin flex max-h-64 flex-col overflow-y-auto rounded-lg',
			validation.has('serverIds') && 'ring-1 ring-error'
		)}
		data-invalid={validation.has('serverIds') ? '' : undefined}
	>
		{#if filteredServers.length === 0}
			<div class="text-muted-content flex items-center justify-center py-8 text-sm">
				{search
					? m.identity_access_api_keys_no_servers_match_search()
					: m.identity_access_api_keys_no_mcp_servers_available()}
			</div>
		{:else}
			{#each filteredServers as server (server.id)}
				<button
					type="button"
					class={twMerge(
						'hover:bg-base-300 flex w-full items-center gap-3 px-3 py-2.5 text-left transition-colors',
						selected(server.id) && 'bg-base-300'
					)}
					onclick={() => toggleServer(server.id)}
				>
					<div class="flex w-full items-center gap-3 overflow-hidden">
						<div class="shrink-0">
							{#if server.icon}
								<img src={server.icon} alt={server.name} class="size-6" />
							{:else}
								<Server class="text-muted-content size-6" />
							{/if}
						</div>
						<div class="flex min-w-0 grow flex-col">
							<div class="flex items-center gap-2">
								<p class="min-w-0 truncate text-sm">{server.name}</p>
								{#if server.legacy}<McpDeprecatedNotice item={server.legacy} />{/if}
							</div>
							{#if server.description}
								<span class="text-muted-content line-clamp-1 text-xs">
									{stripMarkdownToText(server.description)}
								</span>
							{/if}
						</div>
					</div>
					<div class="flex size-5 shrink-0 items-center justify-center">
						{#if selected(server.id)}
							<Check class="text-primary size-5" />
						{/if}
					</div>
				</button>
			{/each}
		{/if}
	</div>
</section>
