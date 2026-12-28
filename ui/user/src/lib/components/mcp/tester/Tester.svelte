<script lang="ts">
	import { page } from '$app/state';
	import Confirm from '$lib/components/Confirm.svelte';
	import CommunitySignUpForm from '$lib/components/admin/license/CommunitySignUpForm.svelte';
	import CommunitySignupPanel from '$lib/components/admin/license/CommunitySignupPanel.svelte';
	import Chat from '$lib/components/mcp/tester/Chat.svelte';
	import ElicitationPrompt from '$lib/components/mcp/tester/ElicitationPrompt.svelte';
	import LogsInspector from '$lib/components/mcp/tester/LogsInspector.svelte';
	import PromptsInspector from '$lib/components/mcp/tester/PromptsInspector.svelte';
	import ResourcesInspector from '$lib/components/mcp/tester/ResourcesInspector.svelte';
	import TesterError from '$lib/components/mcp/tester/TesterError.svelte';
	import ToolsInspector from '$lib/components/mcp/tester/ToolsInspector.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { reloadPage } from '$lib/navigation';
	import { AdminService, type MCPCatalogServer } from '$lib/services';
	import { MCPTesterChat } from '$lib/services/mcp/tester-chat.svelte';
	import {
		MCPTesterSession,
		normalizeTesterSection,
		testerConnectionKey,
		testerStatusLabel,
		type TesterSection,
		type TesterStatus
	} from '$lib/services/mcp/tester.svelte';
	import { license, profile, version } from '$lib/stores';
	import { canRegisterCommunity } from '$lib/stores/license.svelte';
	import { resolve, setUrlParamAndUpdateUrl } from '$lib/url';
	import { KeyRound, MessageSquarePlus, RotateCw, TriangleAlert } from '@lucide/svelte';
	import { onDestroy, untrack, type Snippet } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		server?: MCPCatalogServer;
		serverName: string;
		chatAvailable: boolean;
		chatUnavailableMessage: string;
		active?: boolean;
		loading?: boolean;
		icon?: Snippet;
		headerActions?: Snippet;
		placeholder?: Snippet;
		loadingContent?: Snippet;
		accessDeniedAction?: Snippet;
		reauthenticationAction?: Snippet;
		setupRequiredAction?: Snippet;
		unhealthySecondaryAction?: Snippet;
		onStatus?: (status: TesterStatus, error?: string) => void;
	}

	let {
		server,
		serverName,
		chatAvailable,
		chatUnavailableMessage,
		active = true,
		loading = false,
		icon,
		headerActions,
		placeholder,
		loadingContent,
		accessDeniedAction,
		reauthenticationAction,
		setupRequiredAction,
		unhealthySecondaryAction,
		onStatus
	}: Props = $props();

	let session = $state<MCPTesterSession>();
	let chat = $state<MCPTesterChat>();
	let confirmNewChat = $state(false);
	let activeSection = $derived(normalizeTesterSection(page.url.searchParams.get('tab')));
	let statusLabel = $derived(
		session
			? testerStatusLabel(session.status)
			: server?.deploymentStatus ||
					(server?.configured ? m.core_status_configured() : m.mcps_tester_status_setup_required())
	);

	const sections: Array<{ id: TesterSection; label: string }> = [
		{ id: 'tools', label: m.mcps_tester_tools() },
		{ id: 'prompts', label: m.mcps_tester_prompts() },
		{ id: 'resources', label: m.mcps_tester_resources() },
		{ id: 'chat', label: m.mcps_tester_chat() },
		{ id: 'logs', label: m.mcps_tester_mcp_log() }
	];

	const CARD_CLASS =
		'dark:bg-base-200 dark:border-base-400 bg-base-100 flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-transparent p-4 shadow-sm';

	const hasCommunityOrEnterprise = $derived.by(() => {
		// Obot Cloud is licensed by billing and never needs a community license.
		if (version.current.billingEnabled) return true;
		if (version.current.enterprise || version.current.community || license.current.enterprise)
			return true;
		const { community, enterprise } = license.current.entitlements;
		return community || enterprise;
	});
	const isAdminReadonly = $derived(profile.current.isAdminReadonly?.());

	function showStagedChat(): void {
		setUrlParamAndUpdateUrl(page.url, 'tab', 'chat');
	}

	function requestNewChat(): void {
		if (chat?.hasDiscardableState) {
			confirmNewChat = true;
			return;
		}
		chat?.newChat();
	}

	function startNewChat(): void {
		confirmNewChat = false;
		chat?.newChat();
	}

	export function reconnect(): void {
		void session?.initialize(true);
	}

	let mountedConnectionKey: string | undefined;

	$effect(() => {
		const nextKey = active && !loading ? testerConnectionKey(server) : undefined;
		if (nextKey === mountedConnectionKey) {
			return;
		}

		const previousChat = untrack(() => chat);
		const previousSession = untrack(() => session);
		previousChat?.close();
		previousSession?.close();
		mountedConnectionKey = nextKey;

		if (!nextKey) {
			session = undefined;
			chat = undefined;
			return;
		}

		const target = untrack(() => server);
		if (!target) {
			session = undefined;
			chat = undefined;
			return;
		}

		const mountedSession = new MCPTesterSession(
			target,
			{
				name: 'obot-mcp-tester',
				version: untrack(() => version.current.obot || 'unknown')
			},
			fetch
		);
		session = mountedSession;
		chat = new MCPTesterChat(mountedSession, target.id, fetch);
		void mountedSession.initialize();
	});

	$effect(() => {
		const status = session?.status ?? 'idle';
		const error = session?.error;
		untrack(() => onStatus)?.(status, error);
	});

	onDestroy(() => {
		chat?.close();
		session?.close();
	});
</script>

<div class="flex h-full min-h-0 flex-col gap-3">
	{#if loading}
		<section
			class="dark:bg-base-200 dark:border-base-400 bg-base-100 flex flex-1 items-center justify-center rounded-lg border border-transparent p-6 shadow-sm"
			aria-live="polite"
		>
			{#if loadingContent}
				{@render loadingContent()}
			{:else}
				<Loading class="size-8" />
			{/if}
		</section>
	{:else if !active}
		{#if placeholder}
			{@render placeholder()}
		{/if}
	{:else}
		<header class="flex shrink-0 flex-wrap items-center justify-between gap-3">
			<div class="flex min-w-0 items-center gap-2">
				{#if icon}
					{@render icon()}
				{/if}
				<h1 class="min-w-0 truncate text-lg font-semibold">{serverName}</h1>
				<p class="shrink-0 text-xs text-muted-content">
					{m.mcps_tester_status({ status: statusLabel })}
				</p>
			</div>
			<div class="flex shrink-0 items-center gap-2">
				{#if activeSection === 'chat' && chatAvailable && chat}
					<button type="button" class="btn btn-secondary btn-sm" onclick={requestNewChat}>
						<MessageSquarePlus class="size-4" aria-hidden="true" />
						{m.mcps_tester_new_chat()}
					</button>
				{/if}
				{#if headerActions}
					{@render headerActions()}
				{/if}
			</div>
		</header>

		<nav
			class="border-base-300 dark:border-base-400 flex shrink-0 overflow-x-auto border-b"
			aria-label={m.mcps_tester_sections()}
		>
			{#each sections as section (section.id)}
				<button
					class={twMerge(
						'page-tab min-w-fit py-2 text-center font-medium',
						activeSection === section.id && 'page-tab-active'
					)}
					onclick={() => {
						setUrlParamAndUpdateUrl(page.url, 'tab', section.id);
					}}
					aria-current={activeSection === section.id ? 'page' : undefined}
				>
					{section.label}
					{#if section.id === 'chat' && chat?.approvalNeeded}
						<span class="badge badge-warning badge-sm ml-2">{m.mcps_tester_approval_needed()}</span>
					{/if}
				</button>
			{/each}
		</nav>

		<!-- A server's request for input blocks the operation that raised it, whichever tab started it. -->
		{#if session}
			<ElicitationPrompt {session} {serverName} />
		{/if}

		{#if activeSection === 'logs'}
			<section class={CARD_CLASS}>
				<LogsInspector {session} {serverName} onretry={() => session?.initialize(true)} />
			</section>
		{:else if !session || session.status === 'idle' || session.status === 'initializing'}
			<section
				class="dark:bg-base-200 dark:border-base-400 bg-base-100 rounded-lg border border-transparent p-6 shadow-sm"
				aria-live="polite"
			>
				<h2 class="font-semibold">{m.mcps_tester_connecting_to({ name: serverName })}</h2>
				<p class="mt-1 text-sm text-muted-content">{m.mcps_tester_opening_session()}</p>
			</section>
		{:else if session.status === 'access-denied'}
			{#if session.error}
				<TesterError
					title={m.mcps_tester_access_denied()}
					message={m.mcps_tester_access_denied_description()}
					details={session.errorDetails ?? session.error}
				>
					{#snippet actions()}
						{#if accessDeniedAction}{@render accessDeniedAction()}{/if}
					{/snippet}
				</TesterError>
			{:else}
				<section class="notification-error p-6" role="alert">
					<TriangleAlert class="mb-2 size-5 text-error" aria-hidden="true" />
					<h2 class="font-semibold">{m.mcps_tester_access_denied()}</h2>
					<p class="mt-1 text-sm">
						{m.mcps_tester_access_denied_description()}
					</p>
					{#if accessDeniedAction}
						<div class="mt-4">
							{@render accessDeniedAction()}
						</div>
					{/if}
				</section>
			{/if}
		{:else if session.status === 'reauthentication-required'}
			{#if session.error}
				<TesterError
					title={m.mcps_tester_reauth_required()}
					message={m.mcps_tester_reauth_required_description()}
					details={session.errorDetails ?? session.error}
					severity="warning"
				>
					{#snippet icon()}<KeyRound class="size-5 text-warning" aria-hidden="true" />{/snippet}
					{#snippet actions()}
						{#if session?.authorizationURL}
							<!-- OAuth URLs are supplied by the SDK, not SvelteKit routes. -->
							<!-- eslint-disable svelte/no-navigation-without-resolve -->
							<a
								class="btn btn-primary btn-sm"
								data-sveltekit-reload
								href={session.authorizationURL}>{m.mcps_oauth_authenticate()}</a
							>
							<!-- eslint-enable svelte/no-navigation-without-resolve -->
						{:else if reauthenticationAction}{@render reauthenticationAction()}{/if}
					{/snippet}
				</TesterError>
			{:else}
				<section class="notification-alert p-6" role="status">
					<KeyRound class="mb-2 size-5 text-warning" aria-hidden="true" />
					<h2 class="font-semibold">{m.mcps_tester_reauth_required()}</h2>
					<p class="mt-1 text-sm">{m.mcps_tester_reauth_required_description()}</p>
					{#if session?.authorizationURL}
						<!-- OAuth URLs are supplied by the SDK, not SvelteKit routes. -->
						<!-- eslint-disable svelte/no-navigation-without-resolve -->
						<a
							class="btn btn-primary btn-sm mt-4"
							data-sveltekit-reload
							href={session.authorizationURL}>{m.mcps_oauth_authenticate()}</a
						>
						<!-- eslint-enable svelte/no-navigation-without-resolve -->
					{:else if reauthenticationAction}
						<div class="mt-4">
							{@render reauthenticationAction()}
						</div>
					{/if}
				</section>
			{/if}
		{:else if session.status === 'setup-required'}
			<section class="notification-alert p-6" role="status">
				<TriangleAlert class="mb-2 size-5 text-warning" aria-hidden="true" />
				<h2 class="font-semibold">{m.mcps_tester_setup_required()}</h2>
				<p class="mt-1 text-sm">{m.mcps_tester_setup_required_description()}</p>
				{#if setupRequiredAction}
					<div class="mt-4">
						{@render setupRequiredAction()}
					</div>
				{/if}
			</section>
		{:else if session.status === 'unhealthy' || session.status === 'error'}
			<TesterError
				title={m.mcps_tester_server_unavailable()}
				message={session.error || m.mcps_tester_server_unhealthy()}
				details={session.errorDetails}
			>
				{#snippet actions()}
					<div class="mt-4 flex flex-wrap gap-2">
						<button
							type="button"
							class="btn btn-primary btn-sm"
							onclick={() => session?.initialize(true)}
						>
							<RotateCw class="size-4" aria-hidden="true" />
							{m.mcps_retry()}
						</button>
						{#if unhealthySecondaryAction}
							{@render unhealthySecondaryAction()}
						{/if}
					</div>
				{/snippet}
			</TesterError>
		{:else if session.status === 'ready'}
			<section
				class={activeSection === 'chat' && !chatAvailable && !hasCommunityOrEnterprise
					? 'flex grow justify-center items-center'
					: CARD_CLASS}
			>
				{#if activeSection === 'chat'}
					{#if chatAvailable && chat}
						<Chat {chat} {session} />
					{:else if !hasCommunityOrEnterprise && profile.current.isAdmin?.() && canRegisterCommunity(license.current)}
						<CommunitySignupPanel
							class="mt-4 md:w-md w-full"
							labelledBy="mcp-tester-community-signup-heading"
						>
							<div class="flex flex-col gap-4 p-4 sm:p-6">
								<div class="flex flex-col items-center justify-center gap-2">
									<h2
										id="mcp-tester-community-signup-heading"
										class="shrink-0 text-lg font-semibold"
									>
										{m.mcps_tester_unlock_chat()}
									</h2>
									<p class="max-w-md text-sm font-light">
										{m.mcps_tester_register_prefix()}<b class="font-medium"
											>{m.mcps_tester_register_bold()}</b
										>{m.mcps_tester_register_suffix()}
									</p>
									<p class="max-w-md text-sm font-light">
										{m.mcps_tester_own_provider_prefix()}<a
											class="text-link"
											href={resolve('/models?view=providers')}
											>{m.mcps_tester_own_provider_link()}</a
										>{m.mcps_tester_own_provider_suffix()}
									</p>
								</div>
								<div
									class="rounded-xl border border-base-300/80 bg-base-100/80 p-4 shadow-sm backdrop-blur-sm"
								>
									<CommunitySignUpForm
										endpoint={AdminService.createCommunityLicense}
										onSubmit={reloadPage}
										showHeader={false}
										idPrefix="mcp-tester-community"
										disabled={isAdminReadonly}
									/>
								</div>
							</div>
						</CommunitySignupPanel>
					{:else}
						<h2 class="shrink-0 text-lg font-semibold">{m.mcps_tester_chat()}</h2>
						<div class="bg-base-200 dark:bg-base-300 mt-4 rounded-lg p-4" role="status">
							<h3 class="font-medium">{m.mcps_tester_chat_unavailable()}</h3>
							<p class="mt-1 text-sm text-muted-content">{chatUnavailableMessage}</p>
						</div>
					{/if}
				{:else if activeSection === 'tools'}
					<ToolsInspector {session} />
				{:else if activeSection === 'prompts'}
					<PromptsInspector {session} onstaged={showStagedChat} />
				{:else if activeSection === 'resources'}
					<ResourcesInspector {session} onstaged={showStagedChat} />
				{/if}
			</section>
		{/if}
	{/if}
</div>

<Confirm
	show={confirmNewChat}
	title={m.mcps_tester_new_chat_title()}
	msg={m.mcps_tester_new_chat_msg()}
	note={m.mcps_tester_new_chat_note()}
	type="info"
	submitText={m.mcps_tester_new_chat_submit()}
	onsuccess={startNewChat}
	oncancel={() => (confirmNewChat = false)}
/>
