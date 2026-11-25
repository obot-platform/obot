<script lang="ts">
	import SubjectName from '$lib/components/admin/SubjectName.svelte';
	import type { FieldProps, FieldView } from '$lib/components/form/defineForm';
	import RelationListField from '$lib/components/form/fields/RelationListField.svelte';
	import { m } from '$lib/i18n';
	import type { ModelAccessPolicyManifest } from '$lib/services';
	import { resolveSubjectPickerById } from '$lib/subjectResolver';
	import { getProfileFormContext } from './profileFormContext';
	import { TriangleAlert, UsersRound } from '@lucide/svelte';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { root, validation }: Props = $props();

	let draft = $derived(root as ModelAccessPolicyManifest);
	const ctx = getProfileFormContext();
</script>

<RelationListField
	id="profile-subjects"
	rows={ctx.subjectRows}
	label={m.core_users_groups_and_agents()}
	description={m.models_profile_users_agents_description()}
	addLabel={m.core_add_user_group()}
	emptyMessage={m.core_no_subjects_added()}
	removeLabel={m.core_delete_user_group()}
	loading={ctx.loadingUsersAndGroups}
	readonly={ctx.readonly}
	disabled={ctx.saving}
	required
	invalid={validation.has('subjects')}
	message={validation.message('subjects')}
	onAdd={() => ctx.openUsers()}
	onRemove={(row) => {
		draft.subjects = draft.subjects?.filter(
			(subject) => resolveSubjectPickerById(subject) !== row.id
		);
	}}
>
	{#snippet item(row)}
		<div class="flex min-w-0 items-center gap-2">
			<div
				class="bg-base-300 dark:bg-base-200 flex size-8 shrink-0 items-center justify-center rounded-full"
			>
				<UsersRound class="size-4" />
			</div>
			<div class="flex min-w-0 flex-col">
				<SubjectName
					class="truncate text-sm font-light"
					name={row.displayName}
					disabled={row.disabled}
					agent={row.agent}
				/>
				<span class="text-muted-content text-xs">{row.type}</span>
			</div>
		</div>
	{/snippet}
</RelationListField>

<RelationListField
	id="profile-models"
	rows={ctx.modelRows}
	label={m.models_title()}
	description={m.models_profile_models_description()}
	addLabel={m.models_access_policies_add_model()}
	emptyMessage={m.models_profile_no_models_added()}
	removeLabel={m.models_access_policies_remove_model()}
	loading={ctx.loadingModels && ctx.modelRows.length > 0}
	addDisabled={ctx.saving}
	readonly={ctx.readonly}
	disabled={ctx.saving}
	invalid={validation.has('models')}
	message={validation.message('models')}
	rowInvalid={(row) => validation.has('models') && !!row.warning}
	onAdd={() => ctx.openModels()}
	onRemove={(row) => {
		draft.models = draft.models?.filter((model) => model.id !== row.id) ?? [];
	}}
>
	{#snippet notice()}
		{#if ctx.invalidModelCount > 0}
			<div class="notification-alert mb-2 flex items-start gap-1" role="alert">
				<TriangleAlert class="text-warning size-4 shrink-0" />
				<p class="text-xs">{m.models_access_policies_invalid_models_notice()}</p>
			</div>
		{/if}
	{/snippet}
	{#snippet item(row)}
		<div class="flex min-w-0 flex-col">
			<div class="flex items-center gap-2">
				<span class={row.isPattern ? 'font-mono text-sm' : 'text-sm'}>{row.name}</span>
				{#if row.isAlias}
					<span class="text-muted-content text-xs" class:text-warning={!row.isConfigured}
						>{row.effective}</span
					>
				{/if}
				{#if row.isPattern}
					<span class="bg-base-300 dark:bg-base-400 rounded-full px-2 py-0.5 text-xs font-medium">
						{m.models_access_policies_pattern()}
					</span>
				{/if}
			</div>
			{#if row.isPattern}
				<span class="text-muted-content text-xs">
					{#if (row.matchCount ?? 0) > 0}
						{row.matchCount === 1
							? m.models_access_policies_pattern_matches_one({ count: 1 })
							: m.models_access_policies_pattern_matches_other({
									count: row.matchCount ?? 0
								})}
					{:else}
						{m.models_access_policies_pattern_no_matches()}
					{/if}
				</span>
			{:else if row.detail}
				<span class="text-muted-content text-xs">{row.detail}</span>
			{/if}
			{#if row.warning}
				<span class="text-warning flex items-center gap-1 text-xs">
					<TriangleAlert class="size-3 shrink-0" />
					{row.warning}
				</span>
			{/if}
		</div>
	{/snippet}
</RelationListField>

<RelationListField
	id="profile-budgets"
	rows={ctx.budgets}
	rowKey={(item) => item.key}
	label={m.models_profiles_budgets()}
	description={m.models_profiles_budgets_description()}
	addLabel={m.models_budgets_add()}
	emptyMessage={m.models_profiles_budgets_empty()}
	removeLabel={m.models_budgets_delete()}
	loading={ctx.loadingItems}
	addDisabled={ctx.saving}
	readonly={ctx.readonly}
	disabled={ctx.saving}
	invalid={validation.has('budgets')}
	message={validation.message('budgets')}
	rowInvalid={(item) => validation.has('budgets') && ctx.budgetsWithoutModels.has(item.key)}
	onAdd={() => ctx.openBudget('new')}
	onRemove={(item) => ctx.removeBudget(item)}
>
	{#snippet notice()}
		{#if ctx.budgets.length > 0 && !draft.models?.length}
			<div class="notification-alert mb-2 flex items-center gap-2 p-3 text-sm">
				<TriangleAlert class="size-4 shrink-0" />
				{m.models_profiles_budgets_no_models()}
			</div>
		{/if}
	{/snippet}
	{#snippet item(item)}
		<div class="flex min-w-0 grow flex-col">
			<button
				type="button"
				class="flex min-w-0 grow flex-col text-left"
				aria-label={m.models_profiles_edit_item({ name: item.value.name })}
				onclick={() => ctx.openBudget(item.key)}
			>
				<span class="flex items-center gap-2 text-sm">
					<span class="truncate">{item.value.name}</span>
					{#if !item.value.enabled}
						<span class="badge badge-sm">{m.core_status_disabled()}</span>
					{/if}
					{#if !item.value.id || item.dirty}
						<span class="badge badge-sm badge-outline">{m.models_profile_item_unsaved()}</span>
					{/if}
				</span>
				<span class="text-muted-content truncate text-xs">{ctx.budgetSummary(item)}</span>
			</button>
			{#if ctx.budgetsWithoutModels.has(item.key)}
				<span role="alert" class="text-warning flex items-center gap-1 text-xs">
					<TriangleAlert class="size-3 shrink-0" />
					{m.models_budgets_no_granted_models()}
				</span>
			{/if}
		</div>
	{/snippet}
</RelationListField>

<RelationListField
	id="profile-guardrails"
	rows={ctx.policies}
	rowKey={(item) => item.key}
	label={m.models_profiles_applied_guardrails()}
	description={m.models_profiles_applied_guardrails_description()}
	addLabel={m.models_profiles_add_guardrail()}
	emptyMessage={m.models_profiles_applied_guardrails_empty()}
	removeLabel={m.models_applied_guardrail_remove()}
	loading={ctx.loadingItems}
	addDisabled={ctx.saving}
	readonly={ctx.readonly}
	disabled={ctx.saving}
	onAdd={() => ctx.openPolicy('new')}
	onRemove={(item) => ctx.removePolicy(item)}
>
	{#snippet item(item)}
		<button
			type="button"
			class="flex min-w-0 grow flex-col text-left"
			aria-label={m.models_profiles_edit_item({ name: item.value.name })}
			onclick={() => ctx.openPolicy(item.key)}
		>
			<span class="flex items-center gap-2 text-sm">
				<span class="truncate">{item.value.name}</span>
				{#if !item.value.enabled}
					<span class="badge badge-sm">{m.core_status_disabled()}</span>
				{/if}
				{#if !item.value.id || item.dirty}
					<span class="badge badge-sm badge-outline">{m.models_profile_item_unsaved()}</span>
				{/if}
			</span>
			<span class="text-muted-content truncate text-xs">{ctx.policySummary(item.value)}</span>
		</button>
	{/snippet}
</RelationListField>
