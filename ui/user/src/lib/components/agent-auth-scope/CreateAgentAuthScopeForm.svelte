<script lang="ts">
	import { m } from '$lib/i18n';
	import { ApiKeysService, type APIKeyCreateResponse } from '$lib/services';
	import { API_KEY_CREATABLE_CAPABILITIES } from '$lib/services/api-keys/types';
	import Form from '../form/Form.svelte';
	import {
		dateField,
		defineForm,
		fieldComponent,
		group,
		slot,
		stringField,
		stringListField
	} from '../form/defineForm';
	import AgentAuthScopeServers, { type AgentAuthScopeDraft } from './AgentAuthScopeServers.svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		onCreate: (key: APIKeyCreateResponse) => void;
		onCancel: () => void;
	}

	let { onCreate, onCancel }: Props = $props();

	let draft = $state<AgentAuthScopeDraft>({
		name: '',
		description: '',
		expiresAt: null,
		serverIds: [],
		canAccessLLMProxy: false,
		canAccessSkills: false,
		canAccessDeviceScans: false
	});
	let loading = $state(false);

	function lacksScope(value: AgentAuthScopeDraft) {
		return (
			value.serverIds.length === 0 &&
			!value.canAccessLLMProxy &&
			!value.canAccessSkills &&
			!value.canAccessDeviceScans
		);
	}

	const layout = defineForm<AgentAuthScopeDraft>([
		group({
			children: [
				stringField('name', {
					label: () => m.core_name(),
					required: true,
					domId: 'agent-auth-scope-name'
				}),
				stringField('description', {
					label: () => m.identity_access_api_keys_description_optional(),
					domId: 'agent-auth-scope-description',
					placeholder: () => m.identity_access_api_keys_agent_identity_description_placeholder()
				}),
				dateField('expiresAt', {
					label: () => m.identity_access_api_keys_expiration_date_optional(),
					domId: 'agent-auth-scope-expires',
					placeholder: () => m.identity_access_api_keys_no_expiration(),
					hint: () => m.identity_access_api_keys_leave_empty_no_expiration(),
					minDate: new Date()
				})
			]
		}),
		stringListField('serverIds', {
			addLabel: () => m.identity_access_api_keys_mcp_servers(),
			component: fieldComponent(AgentAuthScopeServers),
			validate: (_ids, value) =>
				lacksScope(value) ? m.identity_access_api_keys_select_server_or_capability() : undefined
		}),
		slot({ id: 'capabilities' }),
		slot({ id: 'spacer' })
	]);

	async function handleCreate() {
		loading = true;
		try {
			const response = await ApiKeysService.createApiKey({
				name: draft.name.trim(),
				description: draft.description.trim() || undefined,
				expiresAt: draft.expiresAt?.toISOString(),
				mcpServerIds: draft.serverIds,
				canAccessLLMProxy: draft.canAccessLLMProxy,
				canAccessSkills: draft.canAccessSkills,
				canAccessDeviceScans: draft.canAccessDeviceScans
			});
			onCreate(response);
		} finally {
			loading = false;
		}
	}
</script>

<Form
	data={draft}
	{layout}
	submitAction="save"
	onSave={handleCreate}
	animate
	{onCancel}
	saveLabel={m.core_save()}
	busy={loading}
>
	{#snippet slot(id)}
		{#if id === 'capabilities'}
			<section class="paper gap-6 p-4">
				<p class="text-lg font-semibold" id="agent-auth-scope-scopes">
					{m.identity_access_api_keys_api_scopes()}
				</p>
				<div class="flex flex-col gap-2" role="group" aria-labelledby="agent-auth-scope-scopes">
					{#each API_KEY_CREATABLE_CAPABILITIES as capability (capability.key)}
						<label
							class={twMerge(
								'bg-base-200 flex items-center gap-3 rounded-lg border border-transparent p-3',
								draft[capability.key] && 'border-primary bg-primary/10'
							)}
						>
							<input
								type="checkbox"
								bind:checked={draft[capability.key]}
								class={twMerge(
									'checkbox checkbox-xs rounded-sm',
									draft[capability.key] && 'checkbox-primary'
								)}
							/>
							<div class="flex flex-col gap-0.5">
								<span class="text-sm font-medium">{capability.label}</span>
								<span class="input-description">{capability.description}</span>
							</div>
						</label>
					{/each}
				</div>
			</section>
		{:else if id === 'spacer'}
			<div class="flex grow"></div>
		{/if}
	{/snippet}
</Form>
