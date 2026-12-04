<script lang="ts">
	import { page } from '$app/state';
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import LanguageSelect from '$lib/components/LanguageSelect.svelte';
	import Menu from '$lib/components/navbar/Menu.svelte';
	import ProfileIcon from '$lib/components/profile/ProfileIcon.svelte';
	import { SEEN_SPLASH_DIALOG_KEY } from '$lib/constants';
	import { m } from '$lib/i18n';
	import { navigateTo } from '$lib/navigation';
	import { AdminService, Group, UserService } from '$lib/services';
	import {
		AiClient,
		COMMAND_SUPPORTED_AI_CLIENTS,
		COMMON_AI_CLIENTS,
		MAGIC_LINK_SUPPORTED_AI_CLIENTS
	} from '$lib/services/user/constants';
	import { profile, responsive, darkMode, userDeviceSettings } from '$lib/stores';
	import { version } from '$lib/stores';
	import { clearProductAnalyticsConsentDeferral } from '$lib/stores/productTelemetryConsent.svelte';
	import { resolve } from '$lib/url';
	import { getUserRoleLabel } from '$lib/utils';
	import ResponsiveDialog from '../ResponsiveDialog.svelte';
	import IconButton from '../primitives/IconButton.svelte';
	import MyAccount from '../profile/MyAccount.svelte';
	import {
		Book,
		LogOut,
		Moon,
		Sun,
		BadgeInfo,
		X,
		CircleFadingArrowUp,
		LayoutDashboard,
		Terminal,
		SquareTerminal
	} from '@lucide/svelte';
	import { twMerge } from 'tailwind-merge';

	let versionDialog = $state<HTMLDialogElement>();

	let recoverySession = $derived(profile.current.isRecoverySession?.() ?? false);
	let showMcpManagement = $derived(
		['/o', '/profile'].some((path) => page.url.pathname.startsWith(path))
	);

	let showUpgradeAvailable = $derived(
		version.current.authEnabled
			? profile.current.isAdmin?.()
				? version.current.upgradeAvailable
				: false
			: version.current.upgradeAvailable
	);

	let setPreferredClientsDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let selectedClients = $state<AiClient[]>([]);
	let menu = $state<ReturnType<typeof Menu>>();

	const clientsMap = $derived(new Map(COMMON_AI_CLIENTS.map((client) => [client.id, client])));
	const clients = $derived.by(() => {
		const selectedSet = new Set(selectedClients);
		return [...MAGIC_LINK_SUPPORTED_AI_CLIENTS, ...COMMAND_SUPPORTED_AI_CLIENTS]
			.sort((a, b) => a.localeCompare(b))
			.map((clientId) => ({
				...(clientsMap.get(clientId) ?? { id: clientId, icon: '', iconDark: '', alt: '' }),
				selected: selectedSet.has(clientId)
			}));
	});

	function getLink(key: string, value: string | boolean) {
		if (typeof value !== 'string') return;

		const repoMap: Record<string, string> = {
			obot: 'https://github.com/obot-platform/obot'
		};

		const [, commit] = value.split('+');
		if (!repoMap[key] || !commit) return;

		return `${repoMap[key]}/commit/${commit}`;
	}

	async function handleBootstrapLogout() {
		try {
			localStorage.removeItem(SEEN_SPLASH_DIALOG_KEY);
			clearProductAnalyticsConsentDeferral();
			await AdminService.bootstrapLogout();
			window.location.href = `/oauth2/sign_out?rd=${profile.current.isBootstrapUser?.() ? '/admin' : '/'}`;
		} catch (err) {
			console.error(err);
		}
	}

	// Logging out of recovery finishes it.
	async function handleRecoveryLogout() {
		try {
			await UserService.finishRecovery();
			navigateTo('/');
		} catch (err) {
			console.error(err);
		}
	}

	async function handleLogout() {
		try {
			localStorage.removeItem(SEEN_SPLASH_DIALOG_KEY);
			clearProductAnalyticsConsentDeferral();
			window.location.href = '/oauth2/sign_out?rd=/';
		} catch (err) {
			console.error(err);
		}
	}
</script>

<Menu
	bind:this={menu}
	title={profile.current.displayName || m.common_anonymous()}
	slide={responsive.isMobile ? 'left' : undefined}
	fixed={responsive.isMobile}
	classes={{
		button: 'btn-circle btn-lg',
		menu: twMerge(
			'p-0 md:w-fit overflow-hidden z-50',
			responsive.isMobile &&
				'rounded-none h-[calc(100vh-64px)] left-0 top-[64px] !rounded-none w-full h-full'
		)
	}}
	id="btn-navbar-profile"
>
	{#snippet icon()}
		<div class="relative shrink-0">
			<ProfileIcon />
			{#if showUpgradeAvailable}
				<CircleFadingArrowUp
					class="text-primary bg-base-100 absolute -right-0.5 -bottom-0.5 z-10 size-3 rounded-full"
				/>
			{/if}
		</div>
	{/snippet}
	{#snippet header()}
		<div class="flex w-full items-center justify-between gap-8 p-4 pb-2">
			<div class="flex items-center gap-3">
				<ProfileIcon class="size-12" />
				<div class="flex grow flex-col">
					<span>
						{profile.current.displayName || m.common_anonymous()}
					</span>
					<span class="text-muted-content text-sm">
						{getUserRoleLabel(profile.current.effectiveRole)}
					</span>
				</div>
			</div>
			<button
				type="button"
				onclick={() => {
					darkMode.setDark(!darkMode.isDark);
				}}
				role="menuitem"
				class="after:content=[''] border-base-400 bg-base-300 dark:bg-base-400 relative cursor-pointer flex-col rounded-full border p-2 shadow-inner after:absolute after:top-1 after:left-1 after:z-0 after:size-7 after:rounded-full after:bg-transparent after:transition-all after:duration-200 dark:border-white/15"
				class:dark-selected={darkMode.isDark}
				class:light-selected={!darkMode.isDark}
			>
				<Sun class="relative z-10 mb-3 size-5" />
				<Moon class="relative z-10 size-5" />
			</button>
		</div>
	{/snippet}
	{#snippet body()}
		<div class="flex flex-col gap-1 px-2 pb-4">
			{#if !recoverySession}
				{#if responsive.isMobile}
					<a
						href="https://docs.obot.ai"
						rel="external noopener noreferrer"
						target="_blank"
						class="dropdown-link"><Book class="size-4" />{m.common_docs()}</a
					>
				{/if}
				{#if profile.current.email && !page.url.pathname.startsWith('/profile')}
					<MyAccount onClose={() => menu?.toggle(false)} />
				{/if}
				<button
					class="dropdown-link"
					onclick={() => {
						selectedClients = userDeviceSettings.aiClientPreference ?? [];
						setPreferredClientsDialog?.open();
						menu?.toggle(false);
					}}
				>
					<Terminal class="size-4" />
					{m.profile_client_preference()}
				</button>
				<a
					class="dropdown-link"
					href={resolve('/install-cli')}
					target="_blank"
					rel="external noopener noreferrer"
				>
					<SquareTerminal class="size-4" />
					{m.profile_install_cli()}
				</a>

				<LanguageSelect onOpen={() => menu?.toggle(false)} />
			{/if}

			{#if recoverySession}
				<button class="dropdown-link" onclick={handleRecoveryLogout}>
					<LogOut class="size-4" />
					{m.profile_log_out()}
				</button>
			{:else if profile.current.isBootstrapUser?.()}
				<button class="dropdown-link" onclick={handleBootstrapLogout}>
					<LogOut class="size-4" />
					{m.profile_log_out()}
				</button>
			{:else}
				<button class="dropdown-link" onclick={handleLogout}>
					<LogOut class="size-4" />
					{m.profile_log_out()}
				</button>
			{/if}
		</div>
		{#if !recoverySession}
			<div class="mt-2 p-2">
				{#if showMcpManagement}
					<a
						href={resolve(
							profile.current.groups.includes(Group.POWERUSER) || profile.current.hasAdminAccess?.()
								? '/dashboard'
								: '/vmcps'
						)}
						rel="external"
						class="dropdown-link"
					>
						<LayoutDashboard class="size-4" />
						{m.profile_app_platform()}
					</a>
				{/if}
				{#if version.current.obot}
					{#if showUpgradeAvailable}
						<div class="text-base-content flex items-center gap-1 p-1 text-[11px]">
							<CircleFadingArrowUp class="text-primary size-4 shrink-0" />
							<p>
								{m.profile_upgrade_available()} <br />
								{m.profile_check_out_the()}
								<a
									rel="external noopener noreferrer"
									target="_blank"
									class="text-link"
									href="https://github.com/obot-platform/obot/releases/latest"
									>{m.profile_latest_release_notes()}</a
								>
							</p>
						</div>
					{/if}
					<div class="text-muted-content flex justify-end p-2 text-xs">
						<div class="flex gap-2">
							{#if version.current.obot}
								{@const link = getLink('obot', version.current.obot)}
								{#if link}
									<a href={link} target="_blank" rel="external noopener noreferrer">
										{version.current.obot}
									</a>
								{/if}
							{/if}
							<button
								use:tooltip={{ disablePortal: true, text: m.profile_versions() }}
								onclick={() => {
									versionDialog?.showModal();
								}}
							>
								<BadgeInfo class="size-3" />
							</button>
						</div>
					</div>
				{/if}
			</div>
		{/if}
	{/snippet}
</Menu>

<dialog bind:this={versionDialog} class="dialog">
	<div class="dialog-container relative z-50 max-w-lg min-w-sm p-4">
		<div class="absolute top-2 right-2">
			<IconButton
				onclick={() => {
					versionDialog?.close();
				}}
			>
				<X class="size-4" />
			</IconButton>
		</div>
		<h4 class="mb-4 text-base font-semibold">{m.profile_version_information()}</h4>
		<div class="flex flex-col gap-1 text-xs">
			{#each Object.entries(version.current) as [key, value] (key)}
				{@const canDisplay = typeof value === 'string' && value && key !== 'sessionStore'}
				{@const link = getLink(key, value)}
				{#if canDisplay}
					<div class="flex justify-between gap-8">
						<span class="font-semibold">{key.replace('github.com/', '')}:</span>
						{#if link}
							<a href={link} target="_blank" rel="external noopener noreferrer">
								{value}
							</a>
						{:else}
							<span>{value}</span>
						{/if}
					</div>
				{/if}
			{/each}
		</div>
	</div>
	<form class="dialog-backdrop">
		<button
			type="button"
			aria-label={m.common_close_dialog()}
			onclick={() => {
				versionDialog?.close();
			}}>{m.common_close()}</button
		>
	</form>
</dialog>

<ResponsiveDialog
	bind:this={setPreferredClientsDialog}
	title={m.profile_client_preference()}
	class="md:w-sm"
>
	<fieldset class="flex flex-col gap-2">
		<label
			class={twMerge(
				'flex items-center justify-between gap-4',
				selectedClients.length === 0 ? 'btn btn-primary rounded-md!' : 'btn rounded-md! px-5!'
			)}
		>
			<div class="flex items-center gap-2">
				<span>{m.profile_no_preference()}</span>
			</div>
			<div class="flex items-center gap-2">
				<input
					id="no-preference"
					type="checkbox"
					class="checkbox text-primary-content border-0 bg-transparent disabled:opacity-100"
					checked={selectedClients.length === 0}
					disabled={selectedClients.length === 0}
					onchange={(e) => {
						e.preventDefault();
						selectedClients = [];
					}}
				/>
			</div>
		</label>
		{#each clients as client (client.id)}
			<label
				class={twMerge(
					'cursor-pointer flex items-center justify-between gap-4',
					client.selected ? 'btn btn-primary rounded-md!' : 'btn rounded-md! px-5!'
				)}
			>
				<div class="flex items-center gap-2">
					<img
						src={client?.iconDark ?? client?.icon}
						alt={client?.alt}
						class="size-4 dark:block hidden"
					/>
					<img src={client?.icon} alt={client?.alt} class="size-4 block dark:hidden" />
					<span>{client?.alt}</span>
				</div>
				<div class="flex items-center gap-2">
					<input
						id={`preferred-client-${client.id}`}
						type="checkbox"
						class="checkbox text-primary-content border-0 bg-transparent"
						checked={client.selected}
						onchange={(e) => {
							e.preventDefault();
							selectedClients = client.selected
								? selectedClients.filter((id) => id !== client.id)
								: [...selectedClients, client.id];
						}}
					/>
				</div>
			</label>
		{/each}
	</fieldset>
	<div class="flex justify-end pt-4 gap-2">
		<button class="btn btn-secondary btn-sm" onclick={() => setPreferredClientsDialog?.close()}>
			{m.common_cancel()}
		</button>
		<button
			class="btn btn-primary btn-sm"
			onclick={() => {
				userDeviceSettings.setAiClientPreference(selectedClients);
				setPreferredClientsDialog?.close();
				selectedClients = [];
			}}
		>
			{m.common_apply()}
		</button>
	</div>
</ResponsiveDialog>

<style lang="postcss">
	.dark-selected::after {
		transform: translateY(2rem);
		background-color: var(--color-base-200);
	}

	.light-selected::after {
		transform: translateY(0);
		background-color: white;
	}
</style>
