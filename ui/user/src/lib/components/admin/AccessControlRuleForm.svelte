<script lang="ts">
	import {
		DEFAULT_MCP_CATALOG_ID,
		ADMIN_ALL_OPTION,
		MCP_ACCESS_POLICY_FIELD_IDS
	} from '$lib/constants';
	import { FORM_PARENT_ROUTES } from '$lib/constants';
	import { m } from '$lib/i18n';
	import {
		AdminService,
		UserService,
		type MCPCatalogServer,
		type AccessControlRule,
		type AccessControlRuleManifest,
		type AccessControlRuleResource,
		type AccessControlRuleSubject,
		type OrgUser,
		type OrgGroup,
		type MCPCatalogEntry
	} from '$lib/services';
	import { getUserRegistry, getMcpValueLabel } from '$lib/services/user/mcp';
	import { profile } from '$lib/stores';
	import { goto } from '$lib/url';
	import { getUserDisplayName } from '$lib/utils';
	import {
		convertSubjectsToTableData,
		resolveSubjects,
		resolveSubjectFromGroup,
		resolveSubjectPickerById
	} from '../../subjectResolver';
	import Confirm from '../Confirm.svelte';
	import Form from '../form/Form.svelte';
	import SubjectNameCell from '../form/cells/SubjectNameCell.svelte';
	import { defineForm, header, relationField, stringField } from '../form/defineForm';
	import SearchMcpServers from './SearchMcpServers.svelte';
	import SearchUsers from './SearchUsers.svelte';
	import { untrack } from 'svelte';

	interface Props {
		accessControlRule?: AccessControlRule;
		onCreate?: (accessControlRule: AccessControlRule) => void;
		onUpdate?: (accessControlRule: AccessControlRule) => void;
		onCancel?: () => void;
		entity?: 'workspace' | 'catalog';
		id?: string | null;
		mcpEntriesContextFn: () => {
			entries: MCPCatalogEntry[];
			servers: MCPCatalogServer[];
			loading: boolean;
		};
		all?: { label: string; description: string };
		readonly?: boolean;
		isAdminView?: boolean;
		animate?: boolean;
	}

	let {
		accessControlRule: initialAccessControlRule,
		onCreate,
		onUpdate,
		onCancel,
		mcpEntriesContextFn,
		readonly,
		isAdminView,
		all = ADMIN_ALL_OPTION,
		id = DEFAULT_MCP_CATALOG_ID,
		entity = 'catalog',
		animate = true
	}: Props = $props();
	let accessControlRule = $state<AccessControlRuleManifest>(
		untrack(
			() =>
				initialAccessControlRule ??
				({
					displayName: '',
					userIDs: [],
					mcpServerCatalogEntryNames: [],
					mcpServerNames: []
				} as AccessControlRuleManifest)
		)
	);
	let savedDisplayName = $state(untrack(() => initialAccessControlRule?.displayName ?? ''));

	let saving = $state<boolean | undefined>();
	let usersAndGroups = $state<{ users: OrgUser[]; groups: OrgGroup[] }>();
	let loadingUsersAndGroups = $state(false);

	let addUserGroupDialog = $state<ReturnType<typeof SearchUsers>>();
	let addMcpServerDialog = $state<ReturnType<typeof SearchMcpServers>>();

	let deletingRule = $state(false);

	const mcpServerAndEntries = $derived(
		mcpEntriesContextFn?.() ?? {
			entries: [],
			servers: [],
			loading: false
		}
	);
	let usersMap = $derived(new Map(usersAndGroups?.users.map((user) => [user.id, user]) ?? []));
	let mcpServersMap = $derived(new Map(mcpServerAndEntries.servers.map((i) => [i.id, i])));
	let mcpEntriesMap = $derived(new Map(mcpServerAndEntries.entries.map((i) => [i.id, i])));

	$effect(() => {
		// Prevent loading users and groups if acr has no subjects
		if (!accessControlRule.subjects || accessControlRule.subjects?.length === 0) {
			loadingUsersAndGroups = false;
			return;
		}

		loadingUsersAndGroups = true;

		// Groups are resolved by ID, not listed: the directory can hold tens of thousands of them and
		// only the ones attached here are needed.
		const controller = new AbortController();

		resolveSubjects(
			accessControlRule.subjects,
			untrack(() => usersAndGroups),
			{ signal: controller.signal }
		)
			.then((resolved) => {
				if (controller.signal.aborted) return;
				usersAndGroups = resolved;
				loadingUsersAndGroups = false;
			})
			.catch((error) => {
				if (controller.signal.aborted) return;
				console.error('Failed to load users and groups:', error);
				loadingUsersAndGroups = false;
			});

		return () => controller.abort();
	});

	function convertMcpServersToTableData(resources: AccessControlRuleResource[]) {
		const owner = initialAccessControlRule?.powerUserID
			? getUserDisplayName(usersMap, initialAccessControlRule.powerUserID)
			: undefined;
		const isMe = initialAccessControlRule?.powerUserID === profile.current?.id;
		return resources.map((resource) => {
			if (resource.type === 'mcpServerCatalogEntry') {
				const entry = mcpEntriesMap.get(resource.id);
				return {
					id: resource.id,
					name: entry?.manifest?.name || '-',
					type: 'mcpentry'
				};
			}

			if (resource.type === 'mcpServer') {
				const server = mcpServersMap.get(resource.id);
				return {
					id: resource.id,
					name: server?.alias || server?.manifest.name || '-',
					type: 'mcpserver'
				};
			}

			const allLabel = owner
				? isMe
					? m.mcps_access_policies_everything_in_my_registry()
					: m.mcps_access_policies_everything_in_owner_registry({ owner })
				: all.label;

			return {
				id: resource.id,
				name: resource.id === '*' ? allLabel : resource.id,
				type: 'selector'
			};
		});
	}

	const layout = defineForm<AccessControlRuleManifest>([
		header({
			title: () => savedDisplayName,
			when: () => !!accessControlRule.id,
			beside: 'registry',
			onDelete: () => {
				deletingRule = true;
			},
			deleteLabel: () => m.mcps_access_policies_delete_catalog()
		}),
		stringField('displayName', {
			label: () => m.core_name(),
			required: true,
			domId: MCP_ACCESS_POLICY_FIELD_IDS.name,
			class: 'paper p-4'
		}),
		relationField('subjects', {
			label: () => m.mcps_access_policies_users_groups(),
			hint: () => m.mcps_access_policies_users_groups_description(),
			domId: MCP_ACCESS_POLICY_FIELD_IDS.usersGroupsSection,
			addButtonId: MCP_ACCESS_POLICY_FIELD_IDS.addUserGroupBtn,
			addLabel: () => m.core_add_user_group(),
			emptyMessage: () => m.core_no_users_or_groups_added(),
			removeLabel: () => m.core_delete_user_group(),
			columns: [
				{ key: 'displayName', title: () => m.core_name(), cell: SubjectNameCell },
				{ key: 'type', title: () => m.core_type() }
			],
			busy: () => loadingUsersAndGroups,
			resolveRows: (subjects) =>
				convertSubjectsToTableData(
					subjects as AccessControlRuleSubject[],
					usersAndGroups?.users ?? [],
					usersAndGroups?.groups ?? []
				),
			openPicker: () => addUserGroupDialog?.open(),
			removeRow: (subjects, row) =>
				(subjects as AccessControlRuleSubject[]).filter(
					(subject) => resolveSubjectPickerById(subject) !== row.id
				)
		}),
		relationField('resources', {
			label: () => m.mcps_servers_tab(),
			hint: () => m.mcps_access_policies_servers_description(),
			domId: MCP_ACCESS_POLICY_FIELD_IDS.serversSection,
			addButtonId: MCP_ACCESS_POLICY_FIELD_IDS.addServerBtn,
			addLabel: () => m.mcps_access_policies_add_server(),
			emptyMessage: () => m.mcps_access_policies_no_entries_servers(),
			removeLabel: () => m.mcps_filters_remove_mcp_server(),
			columns: [{ key: 'name', title: () => m.core_name() }],
			resolveRows: (resources) =>
				convertMcpServersToTableData(resources as AccessControlRuleResource[]),
			openPicker: () => addMcpServerDialog?.open(),
			removeRow: (resources, row) =>
				(resources as AccessControlRuleResource[]).filter((resource) => resource.id !== row.id)
		})
	]);

	function cancel() {
		if (onCancel) onCancel();
		else goto(FORM_PARENT_ROUTES.mcpAccessPolicies);
	}

	async function save() {
		if (!id) return;
		saving = true;
		try {
			let response: AccessControlRule;
			if (accessControlRule.id) {
				response =
					entity === 'workspace'
						? await UserService.updateWorkspaceAccessControlRule(
								id,
								accessControlRule.id,
								accessControlRule
							)
						: await AdminService.updateAccessControlRule(accessControlRule.id, accessControlRule);
				accessControlRule = response;
				savedDisplayName = response.displayName;
				onUpdate?.(response);
			} else {
				response =
					entity === 'workspace'
						? await UserService.createWorkspaceAccessControlRule(id, accessControlRule)
						: await AdminService.createAccessControlRule(accessControlRule);
				accessControlRule = response;
				savedDisplayName = response.displayName;
				onCreate?.(response);
			}
		} finally {
			saving = false;
		}
	}
</script>

<Form
	data={accessControlRule}
	{layout}
	{readonly}
	{saving}
	onSave={save}
	{animate}
	onCancel={cancel}
	saveLabel={!accessControlRule.id ? m.core_save() : m.core_update()}
	saveId={MCP_ACCESS_POLICY_FIELD_IDS.saveBtn}
	cancelDisabled={saving}
>
	{#snippet body(fields)}
		<div class="flex grow flex-col gap-4">
			{@render fields()}
		</div>
	{/snippet}
	{#snippet slot(id)}
		{#if id === 'registry' && !loadingUsersAndGroups && initialAccessControlRule}
			{@const registry = getUserRegistry(initialAccessControlRule, usersMap)}
			{#if registry}
				<div class="dark:bg-base-300 bg-base-400 rounded-full px-3 py-1 text-xs">
					{getMcpValueLabel(registry)}
				</div>
			{/if}
		{/if}
	{/snippet}
</Form>

<SearchUsers
	bind:this={addUserGroupDialog}
	filterIds={accessControlRule.subjects?.map(resolveSubjectPickerById) ?? []}
	onAdd={async (users: OrgUser[], groups: OrgGroup[]) => {
		const existingSubjectIds = new Set(
			accessControlRule.subjects?.map(resolveSubjectPickerById) ?? []
		);
		const newSubjects = [
			...users
				.filter((user: OrgUser) => !existingSubjectIds.has(user.id))
				.map((user: OrgUser) => ({
					type: 'user' as const,
					id: user.id
				})),
			...groups
				.filter((group: OrgGroup) => !existingSubjectIds.has(group.id))
				.map((group: OrgGroup) => resolveSubjectFromGroup(group))
		];
		accessControlRule.subjects = [...(accessControlRule.subjects ?? []), ...newSubjects];
	}}
/>

<SearchMcpServers
	bind:this={addMcpServerDialog}
	type="acr"
	exclude={accessControlRule.resources?.map((resource) => resource.id) ?? []}
	onAdd={async (mcpCatalogEntryIds, mcpServerIds, otherSelectors) => {
		const existingResourceIds = new Set(
			accessControlRule.resources?.map((resource) => resource.id) ?? []
		);
		const newEntryResources = mcpCatalogEntryIds.filter((id) => !existingResourceIds.has(id));
		const newServerResources = mcpServerIds.filter((id) => !existingResourceIds.has(id));

		accessControlRule.resources = [
			...(accessControlRule.resources ?? []),
			...newEntryResources.map((id) => ({ type: 'mcpServerCatalogEntry' as const, id })),
			...newServerResources.map((id) => ({ type: 'mcpServer' as const, id })),
			...otherSelectors.map((id) => ({ type: 'selector' as const, id }))
		];
	}}
	{mcpEntriesContextFn}
	{all}
	{entity}
	{isAdminView}
	workspaceId={entity === 'workspace' ? id : undefined}
/>

<Confirm
	msg={m.core_delete_named_form({ name: savedDisplayName })}
	show={deletingRule}
	onsuccess={async () => {
		if (!accessControlRule.id || !id) return;
		saving = true;
		await (entity === 'workspace'
			? UserService.deleteWorkspaceAccessControlRule(id, accessControlRule.id)
			: AdminService.deleteAccessControlRule(accessControlRule.id));
		goto(FORM_PARENT_ROUTES.mcpAccessPolicies);
	}}
	oncancel={() => (deletingRule = false)}
/>
