<script lang="ts">
	import { FORM_PARENT_ROUTES } from '$lib/constants';
	import { m } from '$lib/i18n';
	import { createAgentLookup } from '$lib/runes/agentLookup.svelte';
	import {
		AdminService,
		type OrgUser,
		type OrgGroup,
		type SkillAccessPolicy,
		type SkillAccessPolicyManifest,
		type SkillAccessPolicyResource,
		type AccessControlRuleSubject,
		type SkillRepository,
		type Skill
	} from '$lib/services';
	import { type AgentIdentity } from '$lib/services/agent-identities';
	import { notifications } from '$lib/stores';
	import { goto } from '$lib/url';
	import {
		convertSubjectsToTableData,
		hasNamedAgent,
		resolveSubjects,
		resolveSubjectPickerById,
		subjectsFromPicker
	} from '../../subjectResolver';
	import Confirm from '../Confirm.svelte';
	import Form from '../form/Form.svelte';
	import SubjectNameCell from '../form/cells/SubjectNameCell.svelte';
	import { defineForm, header, relationField, stringField } from '../form/defineForm';
	import SearchSkills from './SearchSkills.svelte';
	import SearchUsers from './SearchUsers.svelte';
	import { onMount, untrack } from 'svelte';

	interface Props {
		skillAccessPolicy?: SkillAccessPolicy;
		onCreate?: (skillAccessPolicy: SkillAccessPolicy) => void;
		onUpdate?: (skillAccessPolicy: SkillAccessPolicy) => void;
		readonly?: boolean;
	}

	let {
		skillAccessPolicy: initialSkillAccessPolicy,
		onCreate,
		onUpdate,
		readonly
	}: Props = $props();

	type SkillAccessPolicyDraft = SkillAccessPolicyManifest & { id?: string };

	let skillAccessPolicy = $state<SkillAccessPolicyDraft>(
		untrack(
			() =>
				initialSkillAccessPolicy ?? {
					id: undefined,
					displayName: '',
					subjects: [],
					resources: []
				}
		)
	);
	let savedDisplayName = $state(untrack(() => initialSkillAccessPolicy?.displayName ?? ''));

	let saving = $state<boolean | undefined>();
	let usersAndGroups = $state<{ users: OrgUser[]; groups: OrgGroup[] }>();
	// Agent subjects are named from the admin-only agent list, which also holds deleted agents, and from
	// the agents just picked. Anyone else sees the IDs.
	const agentLookup = createAgentLookup(() => hasNamedAgent(skillAccessPolicy.subjects));
	let loadingUsersAndGroups = $state(false);
	let loadingSkills = $state(true);
	let skills = $state<Skill[]>([]);
	let skillRepositories = $state<SkillRepository[]>([]);

	let addUserGroupDialog = $state<ReturnType<typeof SearchUsers>>();
	let addSkillDialog = $state<ReturnType<typeof SearchSkills>>();

	let deletingPolicy = $state(false);

	onMount(async () => {
		try {
			skills = await AdminService.listAllSkills();
			skillRepositories = await AdminService.listSkillRepositories();
		} catch (error) {
			notifications.add(`Failed to load skills or skill repositories: ${error}`);
		} finally {
			loadingSkills = false;
		}
	});

	let skillsMap = $derived(new Map(skills.map((s) => [s.id, s])));
	let skillRepositoriesMap = $derived(new Map(skillRepositories.map((s) => [s.id, s])));

	$effect(() => {
		// Prevent loading users and groups if rule has no subjects
		if (!skillAccessPolicy.subjects || skillAccessPolicy.subjects?.length === 0) {
			loadingUsersAndGroups = false;
			return;
		}

		loadingUsersAndGroups = true;

		// Groups are resolved by ID, not listed: the directory can hold tens of thousands of them and
		// only the ones attached here are needed.
		const controller = new AbortController();

		resolveSubjects(
			skillAccessPolicy.subjects,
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

	function convertResourcesToTableData(resources: SkillAccessPolicyResource[]) {
		return (
			resources
				.map((resource) => {
					if (resource.type === 'skill') {
						const match = skillsMap.get(resource.id);
						return {
							id: resource.id,
							name: match?.name || '-',
							description: match?.description || '-',
							type: 'Skill'
						};
					} else if (resource.type === 'skillRepository') {
						const match = skillRepositoriesMap.get(resource.id);
						return {
							id: resource.id,
							name: match?.displayName || '-',
							description: '',
							type: 'Skill Repository'
						};
					} else if (resource.type === 'selector') {
						return {
							id: resource.id,
							name: resource.id === '*' ? m.skills_access_policies_all_skills() : resource.id,
							description: '',
							type: 'Selector'
						};
					}
					return undefined;
				})
				.filter((resource) => resource !== undefined) ?? []
		);
	}

	const layout = defineForm<SkillAccessPolicyDraft>([
		header({
			title: () => savedDisplayName,
			when: () => !!skillAccessPolicy.id,
			onDelete: () => {
				deletingPolicy = true;
			},
			deleteLabel: () => m.core_delete_policy()
		}),
		stringField('displayName', {
			label: () => m.core_name(),
			required: true,
			domId: 'skill-access-policy-name',
			class: 'paper p-4'
		}),
		relationField('subjects', {
			label: () => m.core_users_groups_and_agents(),
			hint: () => m.skills_access_policies_users_groups_description(),
			required: true,
			itemLabel: () => m.core_noun_user_group_or_agent(),
			domId: 'skill-access-policy-subjects',
			addLabel: () => m.core_add_user_group(),
			emptyMessage: () => m.core_no_subjects_added(),
			removeLabel: () => m.core_delete_user_group(),
			columns: [
				{ key: 'displayName', title: () => m.core_name(), cell: SubjectNameCell },
				{ key: 'type', title: () => m.core_type() }
			],
			busy: () => loadingUsersAndGroups,
			resolveRows: (subjects) =>
				convertSubjectsToTableData(
					(subjects as AccessControlRuleSubject[]) ?? [],
					usersAndGroups?.users ?? [],
					usersAndGroups?.groups ?? [],
					{ agents: agentLookup.current }
				),
			openPicker: () => addUserGroupDialog?.open(),
			removeRow: (subjects, row) =>
				((subjects as AccessControlRuleSubject[]) ?? []).filter(
					(subject) => resolveSubjectPickerById(subject) !== row.id
				)
		}),
		relationField('resources', {
			label: () => m.skills_title(),
			hint: () => m.skills_access_policies_skills_description(),
			required: true,
			itemLabel: () => m.core_noun_skill(),
			domId: 'skill-access-policy-resources',
			addLabel: () => m.skills_access_policies_add_skill(),
			emptyMessage: () => m.skills_access_policies_no_skills_added(),
			removeLabel: () => m.skills_access_policies_remove_skill(),
			columns: [
				{ key: 'name', title: () => m.skills_skill_fallback_title(), cellClass: 'font-light' },
				{ key: 'description', title: () => m.core_description() }
			],
			busy: () => loadingSkills,
			resolveRows: (resources) =>
				convertResourcesToTableData(resources as SkillAccessPolicyResource[]),
			openPicker: () => addSkillDialog?.open(),
			removeRow: (resources, row) =>
				((resources as SkillAccessPolicyResource[]) ?? []).filter(
					(resource) => resource.id !== row.id
				)
		})
	]);

	function cancel() {
		goto(FORM_PARENT_ROUTES.skillAccessPolicies);
	}

	async function save() {
		saving = true;
		try {
			if (skillAccessPolicy.id) {
				const response = await AdminService.updateSkillAccessPolicy(
					skillAccessPolicy.id,
					skillAccessPolicy
				);
				skillAccessPolicy = response;
				savedDisplayName = response.displayName;
				onUpdate?.(response);
			} else {
				const response = await AdminService.createSkillAccessPolicy(skillAccessPolicy);
				skillAccessPolicy = response;
				savedDisplayName = response.displayName;
				onCreate?.(response);
			}
		} finally {
			saving = false;
		}
	}
</script>

<Form
	class="contents"
	data={skillAccessPolicy}
	{layout}
	{readonly}
	{saving}
	onSave={save}
	animate={!skillAccessPolicy?.id}
	onCancel={cancel}
	saveLabel={skillAccessPolicy.id ? m.core_update() : m.core_save()}
	cancelDisabled={saving}
>
	{#snippet body(fields)}
		<div class="flex grow flex-col gap-6">
			{@render fields()}
		</div>
	{/snippet}
</Form>

<SearchSkills
	bind:this={addSkillDialog}
	{skills}
	{skillRepositories}
	onAdd={async (resources: SkillAccessPolicyResource[]) => {
		skillAccessPolicy.resources = [
			...(skillAccessPolicy.resources ?? []),
			...resources.filter(
				(resource) => !skillAccessPolicy.resources?.some((r) => r.id === resource.id)
			)
		];
	}}
	exclude={skillAccessPolicy.resources?.map((resource) => resource.id) ?? []}
/>

<SearchUsers
	bind:this={addUserGroupDialog}
	offerAgents
	wildcardMustBeAlone
	filterIds={skillAccessPolicy.subjects?.map(resolveSubjectPickerById) ?? []}
	onAdd={async (users: OrgUser[], groups: OrgGroup[], agents: AgentIdentity[]) => {
		agentLookup.add(agents);
		skillAccessPolicy.subjects = [
			...(skillAccessPolicy.subjects ?? []),
			...subjectsFromPicker(
				skillAccessPolicy.subjects?.map(resolveSubjectPickerById) ?? [],
				users,
				groups,
				agents
			)
		];
	}}
/>

<Confirm
	msg={savedDisplayName
		? m.core_delete_named_component({ name: savedDisplayName })
		: m.core_delete_this_policy()}
	show={deletingPolicy}
	onsuccess={async () => {
		if (!skillAccessPolicy.id) return;
		saving = true;
		await AdminService.deleteSkillAccessPolicy(skillAccessPolicy.id);
		goto(FORM_PARENT_ROUTES.skillAccessPolicies);
	}}
	oncancel={() => (deletingPolicy = false)}
/>
