<script lang="ts">
	import { FORM_PARENT_ROUTES } from '$lib/constants';
	import { m } from '$lib/i18n';
	import {
		AdminService,
		type MCPTunnel,
		type MCPTunnelManifest,
		type TunnelConnection
	} from '$lib/services';
	import { goto } from '$lib/url';
	import Form from '../form/Form.svelte';
	import {
		defineForm,
		group,
		header,
		slot,
		stringField,
		stringListField
	} from '../form/defineForm';
	import MCPTunnelConnectionStatus from './MCPTunnelConnectionStatus.svelte';
	import { RefreshCw } from '@lucide/svelte';
	import { untrack } from 'svelte';

	interface Props {
		onCancel?: () => void;
		onCreate?: (tunnel: MCPTunnel) => void;
		onDelete?: () => void;
		onRotateSecret?: () => void;
		onUpdate?: (tunnel: MCPTunnel) => void;
		readonly?: boolean;
		tunnel?: MCPTunnel;
		connection?: TunnelConnection;
		connectionsKnown?: boolean;
	}

	type MCPTunnelFormManifest = Omit<MCPTunnelManifest, 'allowedURLs'> & {
		allowedURLs: string[];
	};

	let {
		onCancel,
		onCreate,
		onDelete,
		onRotateSecret,
		onUpdate,
		readonly,
		tunnel,
		connection,
		connectionsKnown
	}: Props = $props();

	let manifest = $state<MCPTunnelFormManifest>(
		untrack(() => ({
			allowedURLs: [...(tunnel?.manifest.allowedURLs ?? [])],
			description: tunnel?.manifest.description ?? '',
			displayName: tunnel?.manifest.displayName ?? ''
		}))
	);
	let saving = $state(false);

	function allowedURLValidation(value: string): string {
		const candidate = value.trim();
		if (!candidate) {
			return m.mcps_tunnels_allowed_url_required();
		}

		const wildcardCount = candidate.split('*').length - 1;
		if (wildcardCount > 1) {
			return m.mcps_tunnels_one_wildcard();
		}
		if (wildcardCount === 1 && !candidate.startsWith('*') && !candidate.endsWith('*')) {
			return m.mcps_tunnels_wildcard_position();
		}

		return '';
	}

	const layout = defineForm<MCPTunnelFormManifest>([
		header({
			title: () => tunnel?.manifest?.displayName ?? '',
			when: () => !!tunnel?.id,
			onDelete: () => onDelete?.(),
			deleteLabel: () => m.mcps_tunnels_delete_tunnel(),
			deleteDisabled: () => saving
		}),
		slot({ id: 'connection', when: () => !!tunnel && connectionsKnown !== undefined }),
		group({
			children: [
				stringField('displayName', {
					label: () => m.mcps_tunnels_display_name(),
					required: true,
					domId: 'mcp-tunnel-display-name'
				}),
				stringField('description', {
					label: () => m.core_description(),
					multiline: true,
					domId: 'mcp-tunnel-description',
					inputClass: 'min-h-28 resize-y',
					placeholder: () => m.mcps_tunnels_description_placeholder()
				}),
				stringListField('allowedURLs', {
					label: () => m.mcps_tunnels_allowed_urls(),
					errorKey: 'allowedURL',
					domId: 'mcp-tunnel-allowed-url',
					addLabel: () => m.mcps_tunnels_allowed_url(),
					removeLabel: (index) => m.mcps_tunnels_delete_allowed_url({ n: index + 1 }),
					placeholder: () => m.mcps_tunnels_allowed_url_placeholder(),
					validateItem: (value) => allowedURLValidation(value) || undefined
				})
			]
		}),
		slot({ id: 'credentials', when: () => !!tunnel })
	]);

	function cancel() {
		if (onCancel) onCancel();
		else goto(FORM_PARENT_ROUTES.tunnels);
	}

	function normalizedManifest(): MCPTunnelManifest {
		return {
			allowedURLs: manifest.allowedURLs.map((value) => value.trim()),
			description: manifest.description?.trim() || undefined,
			displayName: manifest.displayName.trim()
		};
	}

	async function save() {
		if (readonly) return;

		saving = true;
		try {
			const saved = tunnel
				? await AdminService.updateMCPTunnel(tunnel.id, normalizedManifest())
				: await AdminService.createMCPTunnel(normalizedManifest());

			manifest = {
				allowedURLs: [...(saved.manifest.allowedURLs ?? [])],
				description: saved.manifest.description ?? '',
				displayName: saved.manifest.displayName
			};

			if (tunnel) {
				onUpdate?.(saved);
			} else {
				onCreate?.(saved);
			}
		} finally {
			saving = false;
		}
	}
</script>

<Form
	data={manifest}
	{layout}
	{readonly}
	{saving}
	onSave={save}
	animate={!tunnel?.id}
	onCancel={cancel}
	saveLabel={tunnel ? m.core_save_changes() : m.mcps_tunnels_create_tunnel()}
>
	{#snippet fieldHint(name)}
		{#if name === 'allowedURLs'}
			<p class="text-muted-content text-xs font-light">
				{m.mcps_tunnels_allowed_urls_hint_prefix()}
				<code>*</code>
				{m.mcps_tunnels_allowed_urls_hint_middle()}
				<code>*</code>
				{m.mcps_tunnels_allowed_urls_hint_suffix()}
			</p>
		{/if}
	{/snippet}
	{#snippet slot(id)}
		{#if id === 'connection'}
			<MCPTunnelConnectionStatus {connection} known={connectionsKnown} detailed />
		{:else if id === 'credentials' && tunnel}
			<div
				class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-col gap-4 rounded-lg border border-transparent p-4 shadow-sm"
			>
				<h2 class="text-sm font-semibold">{m.mcps_tunnels_credentials()}</h2>
				<div class="grid gap-4 md:grid-cols-2">
					<div class="flex min-w-0 flex-col gap-1">
						<span class="text-muted-content text-xs">{m.mcps_tunnels_tunnel_id()}</span>
						<code class="truncate text-sm" title={tunnel.id}>{tunnel.id}</code>
					</div>
					<div class="flex min-w-0 flex-col gap-1">
						<span class="text-muted-content text-xs">{m.mcps_tunnels_secret_preview()}</span>
						<code class="truncate text-sm" title={tunnel.token}>{tunnel.token}</code>
					</div>
				</div>
				<p class="text-muted-content text-xs font-light">
					{m.mcps_tunnels_secret_shown_once()}
				</p>
			</div>
		{/if}
	{/snippet}
	{#snippet actions(_validation)}
		{#if tunnel}
			<button
				type="button"
				class="btn btn-secondary flex items-center gap-1"
				onclick={onRotateSecret}
			>
				<RefreshCw class="size-4" />
				{m.mcps_tunnels_rotate_secret()}
			</button>
		{/if}
	{/snippet}
</Form>
