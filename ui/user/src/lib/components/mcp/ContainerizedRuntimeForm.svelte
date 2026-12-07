<script lang="ts">
	import Toggle from '$lib/components/Toggle.svelte';
	import FieldError from '$lib/components/form/FieldError.svelte';
	import { MultiValueInput } from '$lib/components/ui/multi-value-input';
	import { m } from '$lib/i18n';
	import type { ObotHeader } from '$lib/services/admin/types';
	import type { ContainerizedRuntimeConfig } from '$lib/services/user/types';
	import IconButton from '../primitives/IconButton.svelte';
	import InjectObotHeaders from './InjectObotHeaders.svelte';
	import { runtimeInvalidAttrs } from './runtimeFieldErrors';
	import { Plus, Trash2 } from '@lucide/svelte';
	import { untrack, type Snippet } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		config: ContainerizedRuntimeConfig;
		startupTimeoutSeconds?: number;
		injectObotHeaders?: ObotHeader[];
		readonly?: boolean;
		showEgressDomains?: boolean;
		defaultDenyAllEgress?: boolean;
		showRequired?: Record<string, boolean>;
		onFieldChange?: (field: string) => void;
		children?: Snippet;
	}
	let {
		config = $bindable(),
		startupTimeoutSeconds = $bindable(),
		injectObotHeaders = $bindable(),
		readonly,
		showEgressDomains = false,
		defaultDenyAllEgress = false,
		showRequired,
		onFieldChange,
		children
	}: Props = $props();

	// Keep saved selections visible when editing an existing server.
	let showAdvanced = $state(untrack(() => Boolean(injectObotHeaders?.length)));

	// Initialize args array if it doesn't exist
	if (!config.args) {
		config.args = [];
	}
	if (!config.egressDomains) {
		config.egressDomains = [];
	}

	const hasEgressDomains = $derived(config.egressDomains.some((domain) => domain.trim()));
	const explicitAllowAll = $derived(
		defaultDenyAllEgress && config.denyAllEgress === false && !hasEgressDomains
	);
	const explicitDenyAll = $derived(!defaultDenyAllEgress && config.denyAllEgress === true);
	const toggleChecked = $derived(defaultDenyAllEgress ? explicitAllowAll : explicitDenyAll);
	const toggleLabel = $derived(
		defaultDenyAllEgress ? m.mcps_egress_allow_all() : m.mcps_egress_deny_all()
	);
	const inputReadonly = $derived(readonly || toggleChecked);
	const egressHelpText = $derived(
		defaultDenyAllEgress ? m.mcps_egress_help_default_deny() : m.mcps_egress_help_default_allow()
	);

	function handleEgressToggle(checked: boolean) {
		if (defaultDenyAllEgress) {
			config.denyAllEgress = checked ? false : undefined;
		} else {
			config.denyAllEgress = checked ? true : undefined;
		}
		if (checked) {
			config.egressDomains = [];
		}
	}

	function addArgument() {
		if (!config.args) {
			config.args = [];
		}
		config.args.push('');
	}

	function removeArgument(index: number) {
		if (config.args) {
			config.args.splice(index, 1);
		}
	}

	function handlePaste(event: ClipboardEvent, index: number) {
		if (readonly || !config.args) return;

		event.preventDefault();
		const pastedText = event.clipboardData?.getData('text');
		if (!pastedText) return;

		const lines = pastedText.split(/[\r\n]+/).filter((line) => line.trim());
		if (lines.length <= 1) {
			config.args[index] = pastedText;
			return;
		}

		// Remove quotes, commas and trim each line
		const cleanedLines = lines.map((line) => {
			let trimmed = line.trim();
			if (trimmed.endsWith(',')) {
				trimmed = trimmed.slice(0, -1).trim();
			}

			if (
				(trimmed.startsWith('"') && trimmed.endsWith('"')) ||
				(trimmed.startsWith("'") && trimmed.endsWith("'"))
			) {
				trimmed = trimmed.slice(1, -1).trim();
			}
			return trimmed;
		});

		config.args[index] = cleanedLines[0];
		for (let j = 1; j < cleanedLines.length; j++) {
			config.args.splice(index + j, 0, cleanedLines[j]);
		}
	}

	function handlePortInput(event: Event) {
		const target = event.target as HTMLInputElement;
		const value = target.value.trim();

		// Allow empty value for intermediate states
		if (value === '') {
			config.port = 0;
			return;
		}

		const port = parseInt(value, 10);
		if (!isNaN(port) && port > 0 && port <= 65535) {
			config.port = port;
		} else {
			// Reset to previous valid value or default
			target.value = config.port > 0 ? config.port.toString() : '';
		}
	}
</script>

<div
	class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-4 rounded-lg border border-transparent p-4 shadow-sm"
>
	<h4 class="text-sm font-semibold">{m.mcps_runtime_containerized_title()}</h4>
	<p class="text-muted-content text-xs">{m.mcps_runtime_http_entries_only()}</p>

	<!-- Image field (required) -->
	<div class="flex items-baseline gap-4">
		<label
			for="containerized-image"
			class={twMerge('w-20 text-sm font-light', showRequired?.image && 'error')}
			>{m.mcps_runtime_image()}</label
		>
		<div class="flex w-full flex-col gap-1">
			<input
				id="containerized-image"
				class={twMerge('text-input-filled dark:bg-base-100 w-full', showRequired?.image && 'error')}
				bind:value={config.image}
				disabled={readonly}
				placeholder={m.mcps_example({ example: 'docker.io/myorg/mcp-server:latest' })}
				onblur={() => {
					if (config.image) {
						config.image = config.image.trim();
					}
				}}
				oninput={() => {
					onFieldChange?.('image');
				}}
				required
				{...runtimeInvalidAttrs(showRequired?.image, 'containerized-image')}
			/>
			<FieldError
				id="containerized-image"
				message={showRequired?.image
					? m.core_value_required({ field: m.mcps_runtime_image() })
					: undefined}
			/>
		</div>
	</div>

	<!-- Port field (required) -->
	<div class="flex items-baseline gap-4">
		<label
			for="containerized-port"
			class={twMerge('w-20 text-sm font-light', showRequired?.port && 'error')}
			>{m.mcps_runtime_port()}</label
		>
		<div class="flex w-full flex-col gap-1">
			<input
				id="containerized-port"
				type="number"
				class={twMerge('text-input-filled dark:bg-base-100 w-full', showRequired?.port && 'error')}
				value={config.port > 0 ? config.port : ''}
				disabled={readonly}
				placeholder={m.mcps_example({ example: '8080' })}
				min="1"
				max="65535"
				required
				oninput={(e) => {
					handlePortInput(e);
					onFieldChange?.('port');
				}}
				{...runtimeInvalidAttrs(showRequired?.port, 'containerized-port')}
			/>
			<FieldError
				id="containerized-port"
				message={showRequired?.port
					? m.core_value_required({ field: m.mcps_runtime_port() })
					: undefined}
			/>
		</div>
	</div>

	<!-- Path field (required) -->
	<div class="flex items-baseline gap-4">
		<label
			for="containerized-path"
			class={twMerge('w-20 text-sm font-light', showRequired?.path && 'error')}
			>{m.mcps_runtime_path()}</label
		>
		<div class="flex w-full flex-col gap-1">
			<input
				id="containerized-path"
				class={twMerge('text-input-filled dark:bg-base-100 w-full', showRequired?.path && 'error')}
				bind:value={config.path}
				disabled={readonly}
				placeholder={m.mcps_example({ example: '/mcp' })}
				onblur={() => {
					if (config.path) {
						config.path = config.path.trim();
					}
				}}
				oninput={() => {
					onFieldChange?.('path');
				}}
				required
				{...runtimeInvalidAttrs(showRequired?.path, 'containerized-path')}
			/>
			<FieldError
				id="containerized-path"
				message={showRequired?.path
					? m.core_value_required({ field: m.mcps_runtime_path() })
					: undefined}
			/>
		</div>
	</div>

	<!-- Health check path field (optional) -->
	<div class="flex items-center gap-4">
		<label for="containerized-healthz-path" class="w-20 text-sm font-light"
			>{m.mcps_runtime_healthz()}</label
		>
		<input
			id="containerized-healthz-path"
			class="text-input-filled dark:bg-base-100 w-full"
			bind:value={config.healthzPath}
			disabled={readonly}
			placeholder={m.mcps_example({ example: '/healthz' })}
			onblur={() => {
				if (config.healthzPath) {
					config.healthzPath = config.healthzPath.trim();
				}
			}}
		/>
	</div>

	<!-- Command field (optional) -->
	<div class="flex items-center gap-4">
		<label for="containerized-command" class="w-20 text-sm font-light"
			>{m.mcps_catalog_uvx_runtime_command()}</label
		>
		<input
			id="containerized-command"
			class="text-input-filled dark:bg-base-100 w-full"
			bind:value={config.command}
			disabled={readonly}
			placeholder={m.mcps_example({ example: 'node server.js' })}
			onblur={() => {
				if (config.command) {
					config.command = config.command.trim();
				}
			}}
		/>
	</div>

	<!-- Arguments field (optional) -->
	{#if config.args}
		<div class="flex gap-4">
			<span class="pt-2.5 text-sm font-light">{m.mcps_runtime_arguments()}</span>
			<div class="flex min-h-10 grow flex-col gap-4">
				{#each config.args as _arg, i (i)}
					<div class="flex items-center gap-2">
						<input
							class="text-input-filled dark:bg-base-100 w-full"
							bind:value={config.args[i]}
							disabled={readonly}
							placeholder={m.mcps_example({ example: '--config /app/config.json' })}
							onblur={() => {
								if (config.args && config.args[i]) {
									config.args[i] = config.args[i].trim();
								}
							}}
							onpaste={(e) => handlePaste(e, i)}
						/>
						{#if !readonly}
							<IconButton
								onclick={() => removeArgument(i)}
								tooltip={{ text: m.mcps_runtime_remove_argument() }}
							>
								<Trash2 class="size-4" />
							</IconButton>
						{/if}
					</div>
				{/each}

				{#if !readonly}
					<div class="flex justify-end">
						<button
							type="button"
							class="btn btn-secondary btn-sm flex items-center gap-1 text-xs"
							onclick={addArgument}
						>
							<Plus class="size-4" />
							{m.mcps_runtime_argument()}
						</button>
					</div>
				{/if}
			</div>
		</div>
	{/if}

	{#if showEgressDomains}
		<div class="flex gap-4">
			<span class="pt-2.5 text-sm font-light">{m.mcps_egress_domains()}</span>
			<div class="flex min-h-10 grow flex-col gap-2">
				<Toggle
					label={toggleLabel}
					labelInline
					checked={toggleChecked}
					disabled={readonly}
					onChange={handleEgressToggle}
				/>
				<MultiValueInput
					bind:value={config.egressDomains}
					class="text-input-filled dark:bg-base-100"
					readonly={inputReadonly}
					placeholder={m.mcps_hit_enter_to_insert()}
				/>
				<p class="text-muted-content text-xs">{egressHelpText}</p>
			</div>
		</div>
	{/if}

	<!-- Startup Timeout -->
	<div class="flex items-baseline gap-4">
		<label
			for="containerized-startup-timeout"
			class={twMerge('text-sm font-light', showRequired?.startupTimeoutSeconds && 'error')}
			>{m.mcps_runtime_startup_timeout()}</label
		>
		<div class="flex flex-col gap-1">
			<input
				type="number"
				id="containerized-startup-timeout"
				min="1"
				placeholder="60"
				bind:value={startupTimeoutSeconds}
				class={twMerge(
					'text-input-filled dark:bg-base-100 w-32',
					showRequired?.startupTimeoutSeconds && 'error'
				)}
				disabled={readonly}
				{...runtimeInvalidAttrs(
					showRequired?.startupTimeoutSeconds,
					'containerized-startup-timeout'
				)}
			/>
			<FieldError
				id="containerized-startup-timeout"
				message={showRequired?.startupTimeoutSeconds
					? m.mcps_runtime_startup_timeout_invalid()
					: undefined}
			/>
		</div>
	</div>

	{@render children?.()}

	{#if injectObotHeaders !== undefined}
		{#if showAdvanced}
			<InjectObotHeaders bind:selected={injectObotHeaders} {readonly} />
		{/if}
		<button
			type="button"
			class="btn btn-text self-start pl-0"
			onclick={() => {
				showAdvanced = !showAdvanced;
				// Hidden attribution settings must not keep sharing caller identity.
				if (!showAdvanced && !readonly) {
					injectObotHeaders = [];
				}
			}}
		>
			{showAdvanced
				? m.mcps_catalog_remote_hide_advanced()
				: m.mcps_catalog_remote_remote_advanced()}
		</button>
	{/if}
</div>
