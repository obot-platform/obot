<script lang="ts">
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import { MCP_FILTERS_FIELD_IDS, PII_BLOCK_TYPES, PII_REDACT_TYPES } from '$lib/constants';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import type { FieldProps, FieldView } from '../form/defineForm';
	import BooleanField from '../form/fields/BooleanField.svelte';
	import StringField from '../form/fields/StringField.svelte';
	import ContainerizedRuntimeForm from '../mcp/ContainerizedRuntimeForm.svelte';
	import CustomConfigurationForm from '../mcp/CustomConfigurationForm.svelte';
	import NpxRuntimeForm from '../mcp/NpxRuntimeForm.svelte';
	import RemoteRuntimeForm from '../mcp/RemoteRuntimeForm.svelte';
	import UvxRuntimeForm from '../mcp/UvxRuntimeForm.svelte';
	import CredentialFilterConfiguration from './CredentialFilterConfiguration.svelte';
	import FilterFormTypeSelection from './FilterFormTypeSelection.svelte';
	import { getFilterFormContext, type FilterDraft } from './filterFormContext';
	import { Eye, EyeOff } from '@lucide/svelte';

	type Props = FieldProps<unknown> & { field: FieldView };

	let { root, validation, readonly }: Props = $props();

	let draft = $derived(root as FilterDraft);
	const ctx = getFilterFormContext();
	let runtime = $derived(ctx.runtime);
	let showSecret = $state(false);

	function runtimeErrors(prefix: string): Record<string, boolean> {
		return Object.fromEntries(
			Object.keys(validation.errors)
				.filter((key) => key.startsWith(prefix))
				.map((key) => [key.slice(prefix.length), true])
		);
	}
	let showRuntimeRequired = $derived(runtimeErrors('runtime.required.'));
	let showRuntimeInvalid = $derived(runtimeErrors('runtime.invalid.'));
	let locked = $derived(readonly || ctx.isPrebuiltEntry);
</script>

{#if !runtime}
	<div
		class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-8 rounded-lg border border-transparent p-4 shadow-sm"
		id={MCP_FILTERS_FIELD_IDS.runtimeFormDetails}
	>
		<StringField
			id="webhook-url"
			name="url"
			label={m.mcps_filters_webhook_url()}
			required
			readonly={locked}
			disabled={locked}
			value={draft.url ?? ''}
			root={draft}
			invalid={validation.has('url')}
			message={validation.message('url')}
			attrs={validation.attrs('url', 'webhook-url')}
			onChange={(value) => (draft.url = typeof value === 'string' ? value : '')}
			{validation}
			field={{
				kind: 'string',
				key: 'url',
				labelClass: 'flex-1 capitalize',
				inputClass: 'dark:bg-base-100 mt-0.5'
			}}
		/>

		<div class="flex flex-col gap-2">
			<label for="webhook-secret" class="flex-1 text-sm font-light capitalize">
				{m.mcps_filters_secret_optional()}
			</label>
			<div class="relative">
				<input
					id="webhook-secret"
					bind:value={draft.secret}
					class="text-input-filled pr-10 dark:bg-base-100"
					type={showSecret ? 'text' : 'password'}
					placeholder={ctx.initialFilter?.hasSecret && !draft.secret ? '*****' : ''}
					disabled={locked}
				/>
				{#if draft.secret || (ctx.initialFilter?.hasSecret && !draft.secret)}
					<button
						type="button"
						class="text-muted-content hover:text-base-content dark:text-muted-content dark:hover:text-base-content absolute top-1/2 right-2 -translate-y-1/2 p-1"
						onclick={() => (showSecret = !showSecret)}
						use:tooltip={{
							text: showSecret ? m.mcps_filters_hide_secret() : m.mcps_filters_show_secret(),
							placement: 'top-end'
						}}
					>
						{#if draft.secret}
							{#if showSecret}
								<EyeOff class="size-4" />
							{:else}
								<Eye class="size-4" />
							{/if}
						{/if}
					</button>
				{/if}
			</div>
			{#if ctx.initialFilter?.hasSecret}
				<div class="flex items-start justify-between gap-4">
					<p class="flex-1 text-xs text-amber-600 dark:text-amber-400">
						{m.mcps_filters_secret_configured()}
					</p>
					{#if !readonly}
						<button
							type="button"
							class="btn btn-error btn-sm shrink-0"
							disabled={ctx.removingSecret || ctx.saving || ctx.isPrebuiltEntry}
							onclick={ctx.handleRemoveSecret}
						>
							{#if ctx.removingSecret}
								<Loading class="inline-block size-3" />
								{m.mcps_filters_removing()}
							{:else}
								{m.mcps_filters_remove_secret()}
							{/if}
						</button>
					{/if}
				</div>
			{:else}
				<p class="text-muted-content text-xs">
					{m.mcps_filters_secret_hint()}
				</p>
			{/if}
		</div>
	</div>
{:else}
	<div class="flex flex-col gap-4" id={MCP_FILTERS_FIELD_IDS.runtimeFormDetails}>
		{#if !ctx.isPrebuiltEntry}
			{#if runtime.runtime === 'npx' && runtime.npxConfig}
				<NpxRuntimeForm
					bind:config={runtime.npxConfig}
					readonly={locked}
					showRequired={showRuntimeRequired}
				>
					{@render toolNameForm()}
				</NpxRuntimeForm>
			{:else if runtime.runtime === 'uvx' && runtime.uvxConfig}
				<UvxRuntimeForm
					bind:config={runtime.uvxConfig}
					readonly={locked}
					showRequired={showRuntimeRequired}
				>
					{@render toolNameForm()}
				</UvxRuntimeForm>
			{:else if runtime.runtime === 'containerized' && runtime.containerizedConfig}
				<ContainerizedRuntimeForm
					bind:config={runtime.containerizedConfig}
					readonly={locked}
					showRequired={showRuntimeRequired}
				>
					{@render toolNameForm()}
				</ContainerizedRuntimeForm>
			{:else if runtime.runtime === 'remote' && runtime.remoteServerConfig}
				<RemoteRuntimeForm
					bind:config={runtime.remoteServerConfig}
					variant="server"
					readonly={locked}
					showRequired={showRuntimeRequired}
					showInvalid={showRuntimeInvalid}
					isNewEntry={!ctx.initialFilter?.id}
					disableStaticOAuth
					disableHostnameOption
				>
					{@render toolNameForm()}
				</RemoteRuntimeForm>
			{/if}
		{/if}

		{#if ctx.isCredentialFilter}
			{#if readonly && ctx.initialFilter?.id}<p class="text-muted-content text-sm">
					Saved credential policy is available only to administrators.
				</p>{:else if ctx.credentialLoadError}<p
					role="alert"
					class="text-error"
					data-invalid={validation.has('credential') ? '' : undefined}
					tabindex="-1"
				>
					{ctx.credentialLoadError}
				</p>{:else if !ctx.credentialConfigurationLoaded}<p>
					Loading saved credential policy...
				</p>{:else}
				<div data-invalid={validation.has('credential') ? '' : undefined}>
					<CredentialFilterConfiguration bind:config={runtime.env} {readonly} />
				</div>
			{/if}
		{:else if runtime.runtime !== 'remote'}
			<CustomConfigurationForm
				bind:config={runtime.env}
				{readonly}
				serverUserType="multiUser"
				isPrebuiltEntry={ctx.isPrebuiltEntry}
				overrideEnvField={[PII_REDACT_TYPES, PII_BLOCK_TYPES]}
				showRequired={showRuntimeRequired.env}
				showInvalid={showRuntimeInvalid.env}
			>
				{#snippet overrideEnvTemplate({ config })}
					{#if config.key === PII_BLOCK_TYPES && runtime}
						<FilterFormTypeSelection bind:config={runtime.env} />
					{/if}
				{/snippet}
			</CustomConfigurationForm>
		{/if}
	</div>
{/if}

{#snippet toolNameForm()}
	<StringField
		id="tool-name"
		name="toolName"
		label={m.mcps_filters_tool_name()}
		required
		readonly={locked}
		disabled={locked}
		value={draft.toolName ?? ''}
		root={draft}
		invalid={validation.has('toolName')}
		message={validation.message('toolName')}
		attrs={validation.attrs('toolName', 'tool-name')}
		onChange={(value) => (draft.toolName = typeof value === 'string' ? value : '')}
		{validation}
		field={{
			kind: 'string',
			key: 'toolName',
			labelClass: 'capitalize',
			inputClass: 'dark:bg-base-100 mt-0.5'
		}}
	/>
	<BooleanField
		id="filter-mutable"
		name="allowedToMutate"
		label={m.mcps_filters_enable_mutable()}
		hint={m.mcps_filters_mutable_hint()}
		required={false}
		readonly={locked}
		disabled={locked}
		value={draft.allowedToMutate ?? false}
		root={draft}
		invalid={false}
		attrs={validation.attrs('allowedToMutate', 'filter-mutable')}
		onChange={(value) => (draft.allowedToMutate = value === true)}
		{validation}
		field={{
			kind: 'boolean',
			key: 'allowedToMutate',
			labelClass: 'text-sm gap-2 font-light text-base-content'
		}}
	/>
{/snippet}
