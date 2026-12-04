<script lang="ts">
	import { page } from '$app/state';
	import Confirm from '$lib/components/Confirm.svelte';
	import DotDotDot from '$lib/components/DotDotDot.svelte';
	import ApiKeyRevealDialog from '$lib/components/agent-auth-scope/ApiKeyRevealDialog.svelte';
	import CreateAgentAuthScopeForm from '$lib/components/agent-auth-scope/CreateAgentAuthScopeForm.svelte';
	import Table from '$lib/components/table/Table.svelte';
	import { completeSave, formOutcome } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import { ApiKeysService, type OrgUser } from '$lib/services';
	import { AUTH_SCOPE_DESCRIPTION } from '$lib/services/api-keys/constants.js';
	import { apiKeyMask, getAPIKeyCapabilityLabels, type APIKey } from '$lib/services/api-keys/types';
	import { profile } from '$lib/stores';
	import { formatTimeAgo, formatTimeUntil } from '$lib/time';
	import { resolve } from '$lib/url';
	import { goto, getTableUrlParamsSort, setSortUrlParams } from '$lib/url';
	import { getUserDisplayName, openUrl } from '$lib/utils';
	import { Info, KeyRound, Trash2 } from '@lucide/svelte';
	import { untrack } from 'svelte';

	interface Props {
		apiKeys: APIKey[];
		users: OrgUser[];
		isAdmin: boolean;
	}

	let { apiKeys: initialApiKeys, users: initialUsers, isAdmin }: Props = $props();
	let apiKeys = $state<APIKey[]>(untrack(() => initialApiKeys));
	let users = $state<OrgUser[]>(untrack(() => initialUsers));

	let deletingKey = $state<APIKey>();
	let loading = $state(false);
	let showCreateNew = $derived(page.url.searchParams.has('new'));
	let created = $state<{ id: string | number; key: string; name: string }>();
	let initSort = $derived(
		getTableUrlParamsSort({ property: isAdmin ? 'userDisplay' : 'name', order: 'asc' })
	);
	let usersMap = $derived(new Map(users.map((user) => [user.id, user])));

	const tableData = $derived(
		apiKeys
			.map((key) => ({
				...key,
				prefix: apiKeyMask(key),
				userDisplay: getUserDisplayName(usersMap, String(key.userId)),
				capabilitiesDisplay: getAPIKeyCapabilityLabels(key),
				createdAtDisplay: formatTimeAgo(key.createdAt).relativeTime,
				lastUsedAtDisplay: key.lastUsedAt
					? formatTimeAgo(key.lastUsedAt).relativeTime
					: m.core_never_used(),
				expiresAtDisplay: key.expiresAt
					? formatTimeUntil(key.expiresAt).relativeTime
					: m.core_never_expires(),
				mcpServerIds: key.mcpServerIds ?? []
			}))
			.filter((key) => (isAdmin ? true : key.userId.toString() === profile.current.id.toString()))
	);

	async function handleDelete() {
		const keyToDelete = deletingKey;
		if (!keyToDelete) return;
		loading = true;
		try {
			await (
				profile.current.isAdmin?.() ? ApiKeysService.deleteAnyApiKey : ApiKeysService.deleteApiKey
			)(keyToDelete.id.toString());
			apiKeys = apiKeys.filter((k) => k.id !== keyToDelete.id);
		} finally {
			loading = false;
			deletingKey = undefined;
		}
	}

	async function handleCreate(newKey: APIKey & { key: string }) {
		apiKeys = [newKey, ...apiKeys];
		created = { id: newKey.id, key: newKey.key, name: newKey.name };
	}

	async function handleRevealClose() {
		const pending = created;
		created = undefined;
		if (pending?.id === undefined) return;
		await completeSave({
			created: true,
			message: formOutcome(pending.name, String(pending.id)).created,
			href: `/identity-access/api-keys/${pending.id}`
		});
	}

	export function showCreateForm() {
		const url = new URL(page.url.toString());
		url.searchParams.set('view', 'api-keys');
		url.searchParams.set('new', 'true');
		goto(url);
	}

	export function hideCreateForm() {
		const url = new URL(page.url.toString());
		url.searchParams.delete('new');
		goto(url, { replaceState: true });
	}
</script>

{#if showCreateNew}
	<div class="h-full w-full">
		<CreateAgentAuthScopeForm onCreate={handleCreate} onCancel={hideCreateForm} />
	</div>
{:else}
	<div class="flex flex-col gap-4">
		{#if isAdmin || apiKeys.length > 0}
			<p class="text-muted-content mb-1 whitespace-pre-line text-sm">
				{AUTH_SCOPE_DESCRIPTION}
			</p>
		{/if}
		{#if apiKeys.length === 0}
			<div class="mt-26 flex w-lg flex-col items-center gap-4 self-center text-center">
				<KeyRound class="text-base-content/80 size-24 opacity-50" />
				<h4 class="text-muted-content text-lg font-semibold">
					{m.identity_access_api_keys_no_identities()}
				</h4>
				<p class="text-muted-content text-sm font-light">
					{isAdmin
						? m.identity_access_api_keys_none_in_system()
						: m.identity_access_api_keys_none_for_you()}
					<br />
					{m.identity_access_api_keys_click_create()}
				</p>

				{#if !isAdmin}
					<div class="notification-info mt-8">
						<div class="flex flex-col gap-2">
							<div class="flex items-center gap-2">
								<Info class="size-4 shrink-0" />
								<p class="text-sm font-semibold">{m.identity_access_api_keys_what_are_these()}</p>
							</div>
							<p class="whitespace-pre-line text-left text-sm font-light">
								{AUTH_SCOPE_DESCRIPTION}
								<button class="text-link inline" onclick={showCreateForm}
									>{m.identity_access_api_keys_create_first()}</button
								>
							</p>
						</div>
					</div>
				{/if}
			</div>
		{:else}
			<Table
				data={tableData}
				fields={isAdmin
					? ['userDisplay', 'name', 'capabilitiesDisplay', 'lastUsedAt', 'expiresAt']
					: ['name', 'capabilitiesDisplay', 'lastUsedAt', 'expiresAt']}
				headers={[
					...(isAdmin ? [{ title: m.core_col_created_by(), property: 'userDisplay' }] : []),
					{ title: m.core_name(), property: 'name' },
					{ title: m.identity_access_api_keys_col_capabilities(), property: 'capabilitiesDisplay' },
					{ title: m.identity_access_api_keys_col_last_used(), property: 'lastUsedAt' },
					{ title: m.identity_access_api_keys_col_expires(), property: 'expiresAt' }
				]}
				filterable={isAdmin ? ['userDisplay', 'name'] : undefined}
				sortable={isAdmin
					? ['userDisplay', 'name', 'lastUsedAt', 'expiresAt']
					: ['lastUsedAt', 'expiresAt']}
				{initSort}
				onSort={setSortUrlParams}
				onClickRow={(d, isCtrlClick) => {
					openUrl(`/identity-access/api-keys/${d.id}`, isCtrlClick);
				}}
				columnMaxWidths={isAdmin
					? { userDisplay: 200, capabilitiesDisplay: 200, description: 200 }
					: undefined}
			>
				{#snippet onRenderColumn(property, d)}
					{#if property === 'description'}
						<span class="text-muted">{d.description || '-'}</span>
					{:else if property === 'capabilitiesDisplay'}
						{#if d.capabilitiesDisplay.length}
							<div class="flex max-w-48 flex-wrap gap-1 py-1">
								{#each d.capabilitiesDisplay as capability (capability)}
									<span class="badge badge-ghost badge-xs whitespace-nowrap">{capability}</span>
								{/each}
								{#if d.mcpServerIds.length}
									<span class="badge badge-ghost badge-xs whitespace-nowrap"
										>{m.identity_access_api_keys_servers_badge()}</span
									>
								{/if}
							</div>
						{:else}
							<span class="text-muted">-</span>
						{/if}
					{:else if property === 'lastUsedAt'}
						{d.lastUsedAtDisplay}
					{:else if property === 'expiresAt'}
						{d.expiresAtDisplay}
					{:else if property === 'prefix'}
						<span class="whitespace-nowrap">{d.prefix}</span>
					{:else}
						{d[property as keyof typeof d]}
					{/if}
				{/snippet}
				{#snippet actions(d)}
					{@render authScopeActions(d)}
				{/snippet}
			</Table>
		{/if}
	</div>
{/if}

{#snippet authScopeActions(d: APIKey)}
	{@const isOwner = d.userId.toString() === profile.current.id.toString()}
	{@const prefix = apiKeyMask(d)}
	{@const url: `/${string}` = `/identity-access/api-keys/${d.id}/${encodeURIComponent(prefix)}`}
	<DotDotDot classes={{ menu: 'min-w-48 p-0' }}>
		{#if profile.current.hasAdminAccess?.()}
			<div
				class="bg-base-100 dark:bg-base-300 rounded-t-xl pt-2 pb-1 pl-4 text-[11px] font-semibold uppercase"
			>
				{m.identity_access_api_keys_view_related_logs()}
			</div>
			<div class="flex flex-col gap-1 p-2 bg-base-200">
				<a class="menu-button" href={resolve(url)}>
					{prefix}
				</a>
			</div>
		{/if}
		{#if profile.current.isAdmin?.() || isOwner}
			<div class="flex flex-col gap-1 p-2 pt-1">
				<button class="menu-button text-error" onclick={() => (deletingKey = d)}>
					<Trash2 class="size-4" />
					{m.core_delete()}
				</button>
			</div>
		{/if}
	</DotDotDot>
{/snippet}

<Confirm
	msg={m.identity_access_delete_named_quoted({ name: `${deletingKey?.name}` })}
	show={Boolean(deletingKey)}
	{loading}
	onsuccess={handleDelete}
	oncancel={() => (deletingKey = undefined)}
/>

<ApiKeyRevealDialog keyValue={created?.key} onClose={handleRevealClose} />
