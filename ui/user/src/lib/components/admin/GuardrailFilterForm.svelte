<script lang="ts">
	import { MCP_FILTERS_FIELD_IDS, PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { parseErrorContent } from '$lib/errors';
	import { FormValidation } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { createAgentLookup } from '$lib/runes/agentLookup.svelte';
	import {
		AdminService,
		type MCPFilter,
		type MCPFilterInput,
		type MCPFilterManifest,
		type MCPFilterResource,
		type MCPFilterWebhookSelector,
		type MCPGuardrail,
		type MCPGuardrailProvider,
		type MCPGuardrailFilterAction,
		type MCPGuardrailFilterDirection,
		type MCPGuardrailFilterSubject,
		type OrgGroup,
		type AccessControlRuleSubject,
		type OrgUser
	} from '$lib/services';
	import { type AgentIdentity } from '$lib/services/agent-identities';
	import { guardrailTypeLabel } from '$lib/services/llm-gateway/guardrail-text';
	import {
		convertSubjectsToTableData,
		hasNamedAgent,
		resolveSubjectPickerById,
		resolveSubjects,
		subjectsFromPicker
	} from '$lib/subjectResolver';
	import { resolve } from '$lib/url';
	import Select from '../Select.svelte';
	import Toggle from '../Toggle.svelte';
	import FieldError from '../form/FieldError.svelte';
	import RequiredMark from '../form/RequiredMark.svelte';
	import RelationListField from '../form/fields/RelationListField.svelte';
	import NewGuardrailDialog from '../guardrails/NewGuardrailDialog.svelte';
	import SearchUsers from './SearchUsers.svelte';
	import SelectorsAndResourcesFormSegment from './SelectorsAndResourcesFormSegment.svelte';
	import SubjectName from './SubjectName.svelte';
	import { Plus, TriangleAlert } from '@lucide/svelte';
	import { onMount, untrack } from 'svelte';
	import { fly } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		filter?: MCPFilterInput;
		onCreate?: (filter?: MCPFilter) => void;
		onUpdate?: (filter?: MCPFilter) => void;
		onCancel?: () => void;
		readonly?: boolean;
	}

	let { filter: initialFilter, onCreate, onUpdate, onCancel, readonly }: Props = $props();

	const duration = PAGE_TRANSITION_DURATION;
	const CONDITION_EXAMPLE = 'mcp_server == "github" && mcp_tool.startsWith("create_")';

	const actionOptions: { value: MCPGuardrailFilterAction; label: string; description: string }[] = [
		{
			value: 'block',
			label: m.guardrails_filter_action_block(),
			description: m.guardrails_filter_action_block_description()
		},
		{
			value: 'redact',
			label: m.guardrails_filter_action_redact(),
			description: m.guardrails_filter_action_redact_description()
		}
	];
	const selectClass =
		'bg-base-200 dark:bg-base-200 dark:border-base-400 border border-transparent shadow-inner';
	const directionOptions: { value: MCPGuardrailFilterDirection; label: string }[] = [
		{ value: 'request', label: m.guardrails_filter_direction_request() },
		{ value: 'response', label: m.guardrails_filter_direction_response() },
		{ value: 'both', label: m.guardrails_filter_direction_both() }
	];
	const conditionVariables = [
		{ name: 'mcp_server', description: m.guardrails_filter_var_mcp_server() },
		{ name: 'mcp_tool', description: m.guardrails_filter_var_mcp_tool() },
		{ name: 'mcp_arguments', description: m.guardrails_filter_var_mcp_arguments() },
		{ name: 'headers', description: m.guardrails_filter_var_headers() },
		{ name: 'user', description: m.guardrails_filter_var_user() }
	];

	let initialFilterId = $derived(initialFilter?.id);

	let filter = $state<{
		name: string;
		resources: MCPFilterResource[];
		selectors: MCPFilterWebhookSelector[];
		disabled: boolean;
		guardrailIDs: string[];
		action: MCPGuardrailFilterAction;
		direction: MCPGuardrailFilterDirection;
		failClosed: boolean;
		samplingRate: number;
		condition: string;
		blockMessage: string;
	}>(
		untrack(() => {
			const guardrail = initialFilter?.guardrail;
			return {
				name: initialFilter?.name ?? '',
				resources: initialFilter?.resources ?? [{ id: 'default', type: 'mcpCatalog' }],
				selectors: initialFilter?.selectors ?? [],
				disabled: initialFilter?.disabled ?? false,
				guardrailIDs: guardrail?.guardrailIDs ?? [],
				// Filters block or redact. Anything else, such as a log-only action saved before it was
				// removed, blocks, as it does when the filter runs.
				action: guardrail?.action === 'redact' ? 'redact' : 'block',
				direction: guardrail?.direction ?? 'both',
				failClosed: guardrail?.failClosed ?? false,
				samplingRate: guardrail?.samplingRate || 100,
				condition: guardrail?.condition ?? '',
				blockMessage: guardrail?.blockMessage ?? ''
			};
		})
	);

	// The picker and the table speak in policy subjects, where everyone is the "All Obot Users" selector.
	// A filter's subjects name it "everyone" instead, so it is mapped here and back in the saved manifest.
	type Subject = AccessControlRuleSubject;
	let subjects = $state<Subject[]>(
		untrack(() =>
			(initialFilter?.guardrail?.subjects ?? []).map((s): Subject => {
				if (s.type === 'everyone') return { type: 'selector', id: '*' };
				return { type: s.type, id: s.id ?? '' };
			})
		)
	);
	// Agent subjects are named from the admin-only agent list, which also holds deleted agents, and from
	// the agents just picked. Anyone else sees the IDs.
	const agentLookup = createAgentLookup(() => hasNamedAgent(subjects));
	let resolved = $state<{ users: OrgUser[]; groups: OrgGroup[] }>({ users: [], groups: [] });
	let searchUsersDialog = $state<ReturnType<typeof SearchUsers>>();

	let guardrails = $state<MCPGuardrail[]>([]);
	let providers = $state<MCPGuardrailProvider[]>([]);
	let guardrailsLoading = $state(true);
	let guardrailsLoadError = $state('');
	let newGuardrailDialog = $state<ReturnType<typeof NewGuardrailDialog>>();

	let saving = $state(false);
	let saveError = $state('');
	let conditionError = $state('');
	let validatingCondition = $state(false);

	onMount(async () => {
		try {
			[guardrails, providers] = await Promise.all([
				AdminService.listMCPGuardrails(),
				AdminService.listMCPGuardrailProviders().catch(() => [] as MCPGuardrailProvider[])
			]);
		} catch (err) {
			guardrailsLoadError = parseErrorContent(err).message;
		} finally {
			guardrailsLoading = false;
		}

		if (subjects.length > 0) {
			resolved = await resolveSubjects(subjects).catch(() => resolved);
		}
	});

	// Validate the condition as it's typed, ignoring answers superseded by later edits.
	let validationSeq = 0;
	$effect(() => {
		const expr = filter.condition.trim();
		const seq = ++validationSeq;
		if (!expr) {
			conditionError = '';
			validatingCondition = false;
			return;
		}
		validatingCondition = true;
		const timer = setTimeout(async () => {
			try {
				const result = await AdminService.validateMCPGuardrailCondition(expr, {
					dontLogErrors: true
				});
				if (seq === validationSeq) conditionError = result.valid ? '' : (result.error ?? '');
			} catch (err) {
				if (seq === validationSeq) conditionError = parseErrorContent(err).message;
			} finally {
				if (seq === validationSeq) validatingCondition = false;
			}
		}, 400);
		return () => clearTimeout(timer);
	});

	let providersByType = $derived(new Map(providers.map((p) => [p.type, p])));
	let guardrailsById = $derived(new Map(guardrails.map((d) => [d.id, d])));
	// Selected guardrails that no longer exist (deleted since the filter was saved).
	let missingGuardrailIDs = $derived(filter.guardrailIDs.filter((id) => !guardrailsById.has(id)));
	let nonRedacting = $derived(
		filter.action === 'redact'
			? guardrails.filter(
					(d) =>
						filter.guardrailIDs.includes(d.id) && providersByType.get(d.type)?.redacts === false
				)
			: []
	);
	let subjectRows = $derived(
		convertSubjectsToTableData(subjects, resolved.users, resolved.groups, {
			agents: agentLookup.current
		})
	);

	const validation = new FormValidation<'name' | 'guardrails' | 'samplingRate' | 'condition'>(
		() => {
			const samplingRate = Number(filter.samplingRate);
			return {
				...(!filter.name.trim() && { name: m.core_value_required({ field: m.core_name() }) }),
				...(filter.guardrailIDs.length === 0 && {
					guardrails: m.core_select_at_least_one({ type: m.core_noun_guardrail() })
				}),
				...((!Number.isFinite(samplingRate) || samplingRate < 1 || samplingRate > 100) && {
					samplingRate: m.guardrails_filter_sampling_rate_invalid()
				}),
				...(conditionError && { condition: conditionError })
			};
		}
	);

	function handleCancel() {
		if (onCancel) {
			onCancel();
		} else if (initialFilterId) {
			onUpdate?.(undefined);
		} else {
			onCreate?.(undefined);
		}
	}

	async function conditionSettled() {
		const deadline = Date.now() + 5000;
		while (validatingCondition && Date.now() < deadline) {
			await new Promise((resolve) => setTimeout(resolve, 50));
		}
	}

	function toggleGuardrail(id: string, checked: boolean) {
		filter.guardrailIDs = checked
			? [...filter.guardrailIDs, id]
			: filter.guardrailIDs.filter((d) => d !== id);
	}

	function buildManifest(): MCPFilterManifest {
		const selectors =
			filter.selectors.length > 0
				? filter.selectors
						.map((s) => ({
							...s,
							identifiers: s.identifiers?.filter((id) => id.trim()) || []
						}))
						.filter((s) => s.method || (s.identifiers && s.identifiers.length > 0))
				: undefined;
		const condition = filter.condition.trim();
		const blockMessage = filter.blockMessage.trim();

		return {
			name: filter.name.trim(),
			resources: filter.resources,
			selectors,
			disabled: filter.disabled,
			guardrail: {
				guardrailIDs: filter.guardrailIDs,
				action: filter.action,
				direction: filter.direction,
				failClosed: filter.failClosed,
				samplingRate: Number(filter.samplingRate),
				subjects: subjects.flatMap((s): MCPGuardrailFilterSubject[] => {
					if (s.type === 'selector') return [{ type: 'everyone' }];
					// A filter has no Obot groups, and the picker does not offer them.
					if (s.type === 'obotGroup') return [];
					return [{ type: s.type, id: s.id }];
				}),
				...(condition ? { condition } : {}),
				...(blockMessage ? { blockMessage } : {})
			}
		};
	}

	async function handleSave() {
		if (saving) return;
		saving = true;
		saveError = '';
		try {
			await conditionSettled();
			if (validatingCondition) {
				conditionError = m.guardrails_condition_still_validating();
				await validation.check();
				return;
			}
			if (!(await validation.check())) return;

			const manifest = buildManifest();
			if (initialFilterId) {
				const result = await AdminService.updateMCPFilter(initialFilterId, manifest);
				onUpdate?.(result);
			} else {
				const result = await AdminService.createMCPFilter(manifest);
				onCreate?.(result);
			}
		} catch (err) {
			saveError = parseErrorContent(err).message;
		} finally {
			saving = false;
		}
	}
</script>

<div
	{@attach validation.attach}
	class="flex h-full w-full flex-col gap-4"
	out:fly={{ x: 100, duration }}
	in:fly={{ x: 100, delay: duration }}
>
	<div class="flex grow flex-col gap-4" out:fly={{ x: -100, duration }} in:fly={{ x: -100 }}>
		{#if !initialFilterId}
			<h1 class="text-2xl font-semibold">{m.guardrails_filter_create_title()}</h1>
		{/if}

		<div
			class="dark:bg-base-200 dark:border-base-400 bg-base-100 rounded-lg border border-transparent p-4"
			id={MCP_FILTERS_FIELD_IDS.basicDetails}
		>
			<div class="flex flex-col gap-6">
				<div class="flex flex-col gap-2">
					<label
						for="filter-name"
						class="flex-1 text-sm font-light capitalize"
						class:error={validation.has('name')}
						>{m.core_name()}
						<RequiredMark invalid={validation.has('name')} /></label
					>
					<div class="flex grow flex-col gap-0.5">
						<input
							bind:value={filter.name}
							class="text-input-filled dark:bg-base-100 mt-0.5"
							class:error={validation.has('name')}
							{...validation.attrs('name', 'filter-name')}
							aria-required="true"
							disabled={readonly}
						/>
						<FieldError id="filter-name" message={validation.message('name')} />
					</div>
				</div>
				<div class="flex flex-col gap-1">
					<span class="text-sm font-light">{m.core_type()}</span>
					<p class="text-sm">{m.guardrails_filter_type_guardrail()}</p>
					<p class="text-muted-content text-xs">
						{m.guardrails_filter_type_description()}
					</p>
				</div>
			</div>
		</div>

		<div
			class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-6 rounded-lg border border-transparent p-4 shadow-sm"
			id={MCP_FILTERS_FIELD_IDS.runtimeFormDetails}
		>
			<div class="flex flex-col gap-2">
				<div class="flex items-start justify-between gap-4">
					<div class="flex flex-col gap-1">
						<span
							id="guardrail-list-label"
							class="text-sm font-light"
							class:text-error={validation.has('guardrails')}
							>{m.guardrails_filter_guardrails()}
							<RequiredMark invalid={validation.has('guardrails')} /></span
						>
						<p class="text-muted-content text-xs">
							{m.guardrails_filter_guardrails_description()}
						</p>
					</div>
					<div class="flex shrink-0 items-center gap-3">
						<a href={resolve('/models?view=guardrails')} class="text-link text-xs"
							>{m.guardrails_manage()}</a
						>
						{#if !readonly}
							<button
								type="button"
								class="btn btn-secondary flex items-center gap-1 text-xs"
								onclick={() => newGuardrailDialog?.open()}
							>
								<Plus class="size-3" />
								{m.guardrails_new()}
							</button>
						{/if}
					</div>
				</div>
				<div
					role="group"
					aria-labelledby="guardrail-list-label"
					class={twMerge(
						'bg-base-200 dark:bg-base-100 rounded-lg p-3 shadow-inner',
						validation.has('guardrails') && 'ring-error ring-1'
					)}
					data-invalid={validation.has('guardrails') ? '' : undefined}
					aria-describedby={validation.has('guardrails') ? 'guardrail-list-error' : undefined}
				>
					{#if guardrailsLoading}
						<Loading class="size-4" />
					{:else if guardrailsLoadError}
						<p class="text-xs text-error">
							{m.guardrails_filter_guardrails_load_failed({ error: guardrailsLoadError })}
						</p>
					{:else}
						<div class="grid grid-cols-1 gap-2 md:grid-cols-2">
							{#each guardrails as guardrail (guardrail.id)}
								<label class="flex items-start gap-2 text-sm">
									<input
										type="checkbox"
										class="checkbox checkbox-sm mt-0.5"
										checked={filter.guardrailIDs.includes(guardrail.id)}
										disabled={readonly}
										onchange={(e) =>
											toggleGuardrail(guardrail.id, (e.target as HTMLInputElement).checked)}
									/>
									<span class="flex flex-col">
										<span>
											{guardrail.name}
											<span class="text-muted-content text-xs">
												{guardrailTypeLabel(
													providersByType.get(guardrail.type) ?? {
														type: guardrail.type,
														label: guardrail.type
													}
												)}
											</span>
										</span>
										{#if guardrail.error}
											<span class="text-xs text-error">{guardrail.error}</span>
										{/if}
									</span>
								</label>
							{:else}
								<p class="text-muted-content text-sm">
									{m.guardrails_filter_no_guardrails()}
								</p>
							{/each}
						</div>
					{/if}
					{#if missingGuardrailIDs.length > 0 && !guardrailsLoading && !guardrailsLoadError}
						<p class="mt-2 text-xs text-error">
							{missingGuardrailIDs.length === 1
								? m.guardrails_filter_missing_guardrails_one({
										ids: missingGuardrailIDs.join(', ')
									})
								: m.guardrails_filter_missing_guardrails_other({
										ids: missingGuardrailIDs.join(', ')
									})}
						</p>
					{/if}
				</div>
				<FieldError id="guardrail-list" message={validation.message('guardrails')} />
			</div>

			<div class="grid grid-cols-1 gap-6 md:grid-cols-2">
				<div class="flex flex-col gap-2">
					<span id="guardrail-action-label" class="text-sm font-light"
						>{m.guardrails_filter_action()}</span
					>
					<Select
						id="guardrail-action"
						class={selectClass}
						ariaLabelledby="guardrail-action-label"
						options={actionOptions.map((o) => ({ id: o.value, label: o.label }))}
						selected={filter.action}
						onSelect={(option) => (filter.action = option.id as MCPGuardrailFilterAction)}
						disabled={readonly}
					/>
					<p class="text-muted-content text-xs">
						{actionOptions.find((o) => o.value === filter.action)?.description}
					</p>
				</div>
				<div class="flex flex-col gap-2">
					<span id="guardrail-direction-label" class="text-sm font-light"
						>{m.guardrails_filter_direction()}</span
					>
					<Select
						id="guardrail-direction"
						class={selectClass}
						ariaLabelledby="guardrail-direction-label"
						options={directionOptions.map((o) => ({ id: o.value, label: o.label }))}
						selected={filter.direction}
						onSelect={(option) => (filter.direction = option.id as MCPGuardrailFilterDirection)}
						disabled={readonly}
					/>
					<p class="text-muted-content text-xs">{m.guardrails_filter_direction_description()}</p>
				</div>
				<div class="flex flex-col gap-2">
					<label
						for="guardrail-sampling-rate"
						class="text-sm font-light"
						class:error={validation.has('samplingRate')}
						>{m.guardrails_filter_sampling_rate()}</label
					>
					<input
						type="number"
						min="1"
						max="100"
						bind:value={filter.samplingRate}
						class="text-input-filled dark:bg-base-100"
						class:error={validation.has('samplingRate')}
						{...validation.attrs('samplingRate', 'guardrail-sampling-rate')}
						disabled={readonly}
					/>
					{#if validation.has('samplingRate')}
						<FieldError id="guardrail-sampling-rate" message={validation.message('samplingRate')} />
					{:else}
						<p class="text-muted-content text-xs">
							{m.guardrails_filter_sampling_rate_description()}
						</p>
					{/if}
				</div>
				<div class="flex flex-col gap-1 md:pt-7">
					<Toggle
						classes={{
							label: 'text-sm gap-2 font-light text-base-content'
						}}
						label={m.guardrails_filter_fail_closed()}
						labelInline
						checked={filter.failClosed}
						disabled={readonly}
						onChange={(checked) => (filter.failClosed = checked)}
					/>
					<p class="text-muted-content text-xs font-light">
						{m.guardrails_filter_fail_closed_description()}
					</p>
				</div>
			</div>

			{#if nonRedacting.length > 0}
				<div class="notification-alert flex items-start gap-2 rounded-md p-3 text-sm">
					<TriangleAlert class="size-4 shrink-0" />
					<span>
						{nonRedacting.length === 1
							? m.guardrails_filter_non_redacting_one({
									names: nonRedacting.map((d) => d.name).join(', ')
								})
							: m.guardrails_filter_non_redacting_other({
									names: nonRedacting.map((d) => d.name).join(', ')
								})}
					</span>
				</div>
			{/if}

			<div class="flex flex-col gap-2">
				<label for="guardrail-block-message" class="text-sm font-light">
					{m.guardrails_filter_block_message()}
				</label>
				<input
					id="guardrail-block-message"
					bind:value={filter.blockMessage}
					class="text-input-filled dark:bg-base-100"
					placeholder={m.guardrails_filter_block_message_placeholder()}
					disabled={readonly}
				/>
			</div>
		</div>

		<RelationListField
			rows={subjectRows}
			label={m.core_users_groups_and_agents()}
			description={m.guardrails_filter_subjects_description()}
			addLabel={m.core_add_user_group()}
			emptyMessage={m.guardrails_filter_subjects_empty()}
			removeLabel={m.guardrails_filter_remove_subject()}
			{readonly}
			onAdd={() => searchUsersDialog?.open()}
			onRemove={(row) =>
				(subjects = subjects.filter((subject) => resolveSubjectPickerById(subject) !== row.id))}
		>
			{#snippet item(row)}
				<div class="flex min-w-0 flex-col">
					<SubjectName
						class="truncate text-sm font-light"
						name={row.displayName}
						disabled={row.disabled}
						agent={row.agent}
					/>
					<span class="text-muted-content truncate text-xs">{row.type}</span>
				</div>
			{/snippet}
		</RelationListField>

		<div class="flex flex-col gap-2">
			<div class="flex flex-col gap-1">
				<h2 class="text-lg font-semibold">{m.guardrails_filter_condition_optional()}</h2>
				<p class="text-muted-content text-sm">
					{m.guardrails_filter_condition_description_before()}
					<a href="https://cel.dev" target="_blank" rel="noopener noreferrer" class="text-link"
						>CEL</a
					>
					{m.guardrails_filter_condition_description_after()}
				</p>
			</div>
			<div
				class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-2 rounded-lg border border-transparent p-4"
			>
				<textarea
					id="guardrail-condition"
					aria-label={m.guardrails_filter_condition()}
					class="text-input-filled dark:bg-base-100 min-h-20 font-mono text-sm"
					class:error={!!conditionError}
					aria-invalid={conditionError ? 'true' : undefined}
					aria-describedby={conditionError ? 'guardrail-condition-error' : undefined}
					placeholder={CONDITION_EXAMPLE}
					bind:value={filter.condition}
					disabled={readonly}></textarea>
				<FieldError id="guardrail-condition" message={conditionError} />
				<div class="text-muted-content grid grid-cols-1 gap-x-4 gap-y-1 text-xs md:grid-cols-2">
					{#each conditionVariables as v (v.name)}
						<span><code class="text-base-content">{v.name}</code> — {v.description}</span>
					{/each}
				</div>
			</div>
		</div>

		<div class="h-px bg-base-400 w-full my-4"></div>

		<SelectorsAndResourcesFormSegment bind:form={filter} {readonly} />

		{#if saveError}
			<div class="notification-error rounded-md p-3 text-sm">{saveError}</div>
		{/if}
	</div>
	{#if !readonly}
		<div
			class="bg-base-200 dark:bg-base-100 dark:text-muted-content sticky bottom-0 left-0 flex w-full justify-end gap-2 py-4 text-gray-400 z-50"
			out:fly={{ x: -100, duration }}
			in:fly={{ x: -100 }}
		>
			<div class="flex w-full justify-between gap-2">
				<div>
					{#if initialFilterId}
						<button
							class={twMerge('text-sm btn btn-soft', filter.disabled ? 'btn-primary' : 'btn-error')}
							disabled={saving}
							onclick={() => {
								filter.disabled = !filter.disabled;
								handleSave();
							}}
						>
							{#if saving}
								<Loading class="size-4" />
							{:else}
								{filter.disabled ? m.mcps_filters_enable() : m.mcps_filters_disable()}
							{/if}
						</button>
					{/if}
				</div>
				<div class="flex gap-2">
					<button class="btn btn-secondary" onclick={handleCancel}>
						{m.common_cancel()}
					</button>
					<button
						id={MCP_FILTERS_FIELD_IDS.saveBtn}
						class="btn btn-primary text-sm"
						disabled={saving}
						onclick={handleSave}
					>
						{#if saving}
							<Loading class="size-4" />
						{:else}
							{m.core_save()}
						{/if}
					</button>
				</div>
			</div>
		</div>
	{/if}
</div>

<SearchUsers
	bind:this={searchUsersDialog}
	offerObotAdmin={false}
	offerAgents
	filterIds={subjects.map(resolveSubjectPickerById)}
	onAdd={(users: OrgUser[], groups: OrgGroup[], agents: AgentIdentity[]) => {
		subjects = [
			...subjects,
			...subjectsFromPicker(subjects.map(resolveSubjectPickerById), users, groups, agents)
		];
		agentLookup.add(agents);
		resolved = { users: [...resolved.users, ...users], groups: [...resolved.groups, ...groups] };
	}}
/>

<NewGuardrailDialog
	bind:this={newGuardrailDialog}
	onCreated={(g) => {
		if (!g.id) return;
		guardrails = [...guardrails, { id: g.id, name: g.name, type: g.type, error: g.error }];
		filter.guardrailIDs = [...filter.guardrailIDs, g.id];
	}}
/>
