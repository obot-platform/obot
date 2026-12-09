<script lang="ts">
	import { resolve } from '$app/paths';
	import ResponsiveDialog, {
		type ResponsiveDialogAnimate
	} from '$lib/components/ResponsiveDialog.svelte';
	import SensitiveInput from '$lib/components/SensitiveInput.svelte';
	import LocalAuthInitialUserForm from '$lib/components/admin/LocalAuthInitialUserForm.svelte';
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import { MultiValueInput } from '$lib/components/ui/multi-value-input';
	import { LOCAL_AUTH_MIN_PASSWORD_LENGTH } from '$lib/constants';
	import { parseErrorContent } from '$lib/errors';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { AdminService, type AuthProvider, type LocalAuthUser } from '$lib/services';
	import { darkMode, profile } from '$lib/stores';
	import {
		ArrowLeft,
		CircleAlert,
		KeyRound,
		Trash2,
		Undo2,
		UserPlus,
		Check,
		X
	} from '@lucide/svelte';
	import type { Snippet } from 'svelte';
	import { SvelteMap, SvelteSet } from 'svelte/reactivity';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		provider?: AuthProvider;
		values?: Record<string, string>;
		readonly?: boolean;
		bootstrap?: boolean;
		// Save the email-domains config. Returns an error message, or undefined on success.
		onConfigure: (form: Record<string, string>) => Promise<string | undefined>;
		// Called after the modal closes, with the number of local users that currently exist.
		onClose?: (userCount: number) => void;
		animate?: ResponsiveDialogAnimate;
		// First-time onboarding: skip domain collection, auto-configure, and collect a single
		// initial user instead of the full users-management flow.
		required?: boolean;
		additionalActions?: Snippet;
		// True when this dialog is the first step of a provider switch. The account created here is
		// signed in with immediately to prove the switch works, so a forced password change would
		// put that sign-in behind the restricted-session wall. The toggle stays available.
		switchingProvider?: boolean;
	}

	const {
		provider,
		values,
		readonly,
		bootstrap = false,
		onConfigure,
		onClose,
		animate,
		required,
		additionalActions,
		switchingProvider
	}: Props = $props();

	// A support recovery session may only reset passwords, and only while Local serves sign-ins. Its
	// resets always force a password change, so it gets no toggle.
	const recovery = $derived(!!profile.current.isRecoveryUser?.());

	const DOMAINS_KEY = 'OBOT_AUTH_PROVIDER_EMAIL_DOMAINS';

	let dialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let createInitialUserDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	// The modal is a two-step flow: configure the provider, then manage its users. Users can only
	// be created once the provider is configured (the server needs the allowed-domains credential),
	// so an unconfigured provider opens on 'config'. A configured provider opens on 'users' during a
	// switch. Bootstrap setup skips configuration entirely and stays on user management.
	let step = $state<'config' | 'users'>('config');
	let domains = $state('');
	let configuring = $state(false);
	let configured = $state(false);
	let configError = $state<string>();

	let users = $state<LocalAuthUser[]>([]);
	let loadingUsers = $state(false);
	let saving = $state(false);

	let userError = $state<string[]>();
	let newUserError = $state<string>();
	let draftError = $state<string>();

	let newUsers = $state<{ email: string; password: string; requirePasswordChange: boolean }[]>([]);
	let draftingNewUser = $state(false);
	let draftEmail = $state('');
	let draftPassword = $state('');
	let draftRequirePasswordChange = $state(true);
	let shakingDraft = $state(false);
	let draftReset = $state<{
		id: LocalAuthUser['id'];
		password: string;
		requirePasswordChange: boolean;
	}>();
	let shakingReset = $state(false);
	let resetPassword = new SvelteMap<
		LocalAuthUser['id'],
		{ password: string; requirePasswordChange: boolean }
	>();
	let deleteUsers = new SvelteSet<LocalAuthUser['id']>();

	let shakeTimeout: ReturnType<typeof setTimeout> | undefined;
	let initialUserDialogOpen = $state(false);
	let initialUserCount = $state(0);

	const DRAFT_EMAIL_ID = 'local-user-email-draft';
	const DRAFT_PASSWORD_ID = 'local-user-password-draft';
	const DRAFT_CONFIRM_ID = 'local-user-confirm-draft';
	const NEW_USER_ERROR_ID = 'local-auth-new-user-error';
	const DRAFT_RESET_ERROR_ID = 'local-auth-draft-reset-error';

	const hasPendingChanges = $derived(
		newUsers.length > 0 || resetPassword.size > 0 || deleteUsers.size > 0
	);

	const canAddUser = $derived(
		!recovery && (!bootstrap || users.length - deleteUsers.size + newUsers.length === 0)
	);
	// The server refuses Local's users to a support recovery session unless Local is the configured
	// provider. Asking anyway would only show the 403.
	const canListUsers = $derived(!recovery || !!provider?.configured);

	function resetDialogState() {
		domains = values?.[DOMAINS_KEY] ?? '*';
		configError = undefined;
		userError = undefined;
		newUserError = undefined;
		draftError = undefined;
		newUsers = [];
		draftingNewUser = false;
		draftEmail = '';
		draftPassword = '';
		draftRequirePasswordChange = !switchingProvider && !bootstrap;
		draftReset = undefined;
		shakingDraft = false;
		shakingReset = false;
		clearTimeout(shakeTimeout);
		resetPassword.clear();
		deleteUsers.clear();
		users = [];
	}

	function openBootstrapSetup() {
		initialUserCount = 0;
		initialUserDialogOpen = true;
		createInitialUserDialog?.open();
	}

	export function open() {
		if (required) {
			openBootstrapSetup();
		} else {
			resetDialogState();
			configured = !!(provider?.configured || provider?.staged);
			step =
				canListUsers && (bootstrap || recovery || (switchingProvider && configured))
					? 'users'
					: 'config';
			dialog?.open();
			if (step === 'users') showUsers();
		}
	}

	export function close() {
		dialog?.close();
		initialUserDialogOpen = false;
		createInitialUserDialog?.close();
	}

	async function handleDialogClose() {
		try {
			onClose?.(canListUsers ? (await AdminService.listLocalAuthUsers()).length : 0);
		} catch {
			onClose?.(0);
		}
	}

	async function handleSubmit(e?: SubmitEvent) {
		e?.preventDefault();
		if (readonly) return;

		if (!domains.trim()) {
			configError = m.identity_access_auth_providers_local_auth_domains_required();
			return;
		}

		configuring = true;
		configError = undefined;
		try {
			const err = await onConfigure({ [DOMAINS_KEY]: domains });
			if (err) {
				configError = err;
				return;
			}
			configured = true;
			// A support recovery session can't create the user that a switch to Local signs in with, so
			// staging closes the dialog, and the provider view resumes the staged switch at sign-in.
			if (switchingProvider && !recovery) {
				step = 'users';
				await showUsers();
			} else {
				close();
			}
		} finally {
			configuring = false;
		}
	}

	// Entering the users step with nothing to manage: skip the empty state and open the draft form,
	// since creating a user is the only thing left to do here.
	async function showUsers() {
		await refreshUsers();
		if (readonly || userError || users.length > 0) return;
		addNewUser();
	}

	async function refreshUsers(forwardError?: string) {
		loadingUsers = true;
		userError = forwardError ? [forwardError] : undefined;
		try {
			users = await AdminService.listLocalAuthUsers();
		} catch (err) {
			const loadError = errorMessage(
				err,
				m.identity_access_auth_providers_local_auth_load_users_failed()
			);
			userError = [...(forwardError ? [forwardError] : []), loadError];
		} finally {
			loadingUsers = false;
		}
	}

	function prefersReducedMotion() {
		return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
	}

	function announceNewUserError(message: string) {
		newUserError = undefined;
		queueMicrotask(() => {
			newUserError = message;
		});
	}

	function announceDraftError(message: string) {
		draftError = undefined;
		queueMicrotask(() => {
			draftError = message;
		});
	}

	function shake(kind: 'new-user' | 'reset') {
		if (prefersReducedMotion()) return;

		if (kind === 'new-user') {
			shakingDraft = false;
			requestAnimationFrame(() => {
				shakingDraft = true;
				clearTimeout(shakeTimeout);
				shakeTimeout = setTimeout(() => {
					shakingDraft = false;
				}, 400);
			});
			return;
		}

		shakingReset = false;
		requestAnimationFrame(() => {
			shakingReset = true;
			clearTimeout(shakeTimeout);
			shakeTimeout = setTimeout(() => {
				shakingReset = false;
			}, 400);
		});
	}

	function focusDraftField() {
		if (!draftingNewUser) return;

		const emailEl = document.getElementById(DRAFT_EMAIL_ID) as HTMLInputElement | null;
		const passwordEl = document.getElementById(DRAFT_PASSWORD_ID) as HTMLInputElement | null;
		const confirmEl = document.getElementById(DRAFT_CONFIRM_ID);

		const emailReady = Boolean(draftEmail.trim() && emailEl?.checkValidity());
		const passwordReady = draftPassword.length >= LOCAL_AUTH_MIN_PASSWORD_LENGTH;
		const target = !emailReady ? emailEl : !passwordReady ? passwordEl : confirmEl;
		const scrollBehavior = prefersReducedMotion() ? 'auto' : 'smooth';

		target?.scrollIntoView({ block: 'nearest', behavior: scrollBehavior });
		target?.focus();
	}

	function focusResetField() {
		if (!draftReset) return;

		const passwordId = `reset-password-${draftReset.id}`;
		const confirmId = `reset-confirm-${draftReset.id}`;
		const passwordEl = document.getElementById(passwordId) as HTMLInputElement | null;
		const confirmEl = document.getElementById(confirmId);
		const passwordReady = draftReset.password.length >= LOCAL_AUTH_MIN_PASSWORD_LENGTH;
		const target = !passwordReady ? passwordEl : confirmEl;
		const scrollBehavior = prefersReducedMotion() ? 'auto' : 'smooth';

		target?.scrollIntoView({ block: 'nearest', behavior: scrollBehavior });
		target?.focus();
	}

	function attentionDraftNewUser(message: string) {
		announceNewUserError(message);
		shake('new-user');
		queueMicrotask(() => focusDraftField());
	}

	function attentionDraftReset(message: string) {
		announceDraftError(message);
		shake('reset');
		queueMicrotask(() => focusResetField());
	}

	function addNewUser() {
		if (!canAddUser) return;

		if (draftingNewUser) {
			attentionDraftNewUser(m.identity_access_auth_providers_local_auth_finish_new_before_adding());
			return;
		}
		if (draftReset) {
			attentionDraftReset(m.identity_access_auth_providers_local_auth_finish_reset_before_adding());
			return;
		}
		newUserError = undefined;
		draftEmail = '';
		draftPassword = '';
		draftRequirePasswordChange = !switchingProvider && !bootstrap;
		draftingNewUser = true;
	}

	function isCommitKey(e: KeyboardEvent) {
		return e.key === 'Enter' && !e.isComposing && e.keyCode !== 229;
	}

	function handleDraftNewUserKeydown(e: KeyboardEvent) {
		if (!isCommitKey(e)) return;
		e.preventDefault();
		confirmNewUser();
	}

	function handleDraftResetKeydown(e: KeyboardEvent) {
		if (!isCommitKey(e)) return;
		e.preventDefault();
		confirmResetPassword();
	}

	function confirmNewUser(): boolean {
		if (!draftingNewUser) return false;

		if (!draftEmail.trim() || !draftPassword) {
			attentionDraftNewUser(m.identity_access_auth_providers_local_auth_fill_email_password());
			return false;
		}
		if (draftPassword.length < LOCAL_AUTH_MIN_PASSWORD_LENGTH) {
			attentionDraftNewUser(
				m.identity_access_auth_providers_local_auth_password_min({
					min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
				})
			);
			return false;
		}

		newUsers.push({
			email: draftEmail.trim(),
			password: draftPassword,
			requirePasswordChange: draftRequirePasswordChange
		});
		draftingNewUser = false;
		draftEmail = '';
		draftPassword = '';
		draftRequirePasswordChange = !switchingProvider && !bootstrap;
		newUserError = undefined;
		return true;
	}

	function cancelDraftNewUser() {
		draftingNewUser = false;
		draftEmail = '';
		draftPassword = '';
		draftRequirePasswordChange = !switchingProvider && !bootstrap;
		newUserError = undefined;
	}

	function removeNewUser(index: number) {
		if (draftingNewUser) {
			attentionDraftNewUser(m.identity_access_auth_providers_local_auth_apply_or_remove_new());
			return;
		}
		newUsers.splice(index, 1);
	}

	function startResetPassword(user: LocalAuthUser) {
		if (draftingNewUser) {
			attentionDraftNewUser(
				m.identity_access_auth_providers_local_auth_finish_new_before_updating()
			);
			return;
		}
		if (draftReset) {
			attentionDraftReset(
				draftReset.id === user.id
					? m.identity_access_auth_providers_local_auth_confirm_reset_first()
					: m.identity_access_auth_providers_local_auth_finish_reset_before_resetting()
			);
			return;
		}

		draftError = undefined;
		const pending = resetPassword.get(user.id);
		draftReset = {
			id: user.id,
			password: pending?.password ?? '',
			requirePasswordChange: pending?.requirePasswordChange ?? true
		};
	}

	function confirmResetPassword(): boolean {
		if (!draftReset) return false;

		if (!draftReset.password || draftReset.password.length < LOCAL_AUTH_MIN_PASSWORD_LENGTH) {
			attentionDraftReset(
				!draftReset.password
					? m.identity_access_auth_providers_local_auth_fill_password()
					: m.identity_access_auth_providers_local_auth_password_min({
							min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
						})
			);
			return false;
		}

		resetPassword.set(draftReset.id, {
			password: draftReset.password,
			requirePasswordChange: draftReset.requirePasswordChange
		});
		draftReset = undefined;
		draftError = undefined;
		return true;
	}

	function cancelResetPassword() {
		draftReset = undefined;
		draftError = undefined;
	}

	function markDeleted(user: LocalAuthUser) {
		if (draftingNewUser) {
			attentionDraftNewUser(
				m.identity_access_auth_providers_local_auth_finish_new_before_updating()
			);
			return;
		}
		if (draftReset && draftReset.id !== user.id) {
			attentionDraftReset(
				m.identity_access_auth_providers_local_auth_finish_reset_before_updating()
			);
			return;
		}

		if (draftReset?.id === user.id) {
			draftReset = undefined;
			draftError = undefined;
		}
		deleteUsers.add(user.id);
		resetPassword.delete(user.id);
	}

	function undoDelete(user: LocalAuthUser) {
		if (bootstrap && (newUsers.length > 0 || draftingNewUser)) {
			userError = [m.identity_access_auth_providers_local_auth_remove_new_before_restoring()];
			return;
		}

		deleteUsers.delete(user.id);
	}

	function validatePending(): string | undefined {
		if (draftingNewUser) {
			return m.identity_access_auth_providers_local_auth_finish_new_before_saving();
		}
		if (draftReset) {
			return m.identity_access_auth_providers_local_auth_finish_reset_before_saving();
		}
		for (const user of newUsers) {
			if (!user.email.trim()) {
				return m.identity_access_auth_providers_local_auth_new_user_needs_email();
			}
			if (user.password.length < LOCAL_AUTH_MIN_PASSWORD_LENGTH) {
				return m.identity_access_auth_providers_local_auth_password_min({
					min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
				});
			}
		}
		for (const [id, { password }] of resetPassword) {
			if (deleteUsers.has(id)) continue;
			if (password.length < LOCAL_AUTH_MIN_PASSWORD_LENGTH) {
				return m.identity_access_auth_providers_local_auth_password_min({
					min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
				});
			}
		}
		return undefined;
	}

	async function handleSave(e: SubmitEvent) {
		e.preventDefault();

		if (readonly || (!hasPendingChanges && !draftingNewUser && !draftReset)) {
			close();
			return;
		}

		if (draftingNewUser && !confirmNewUser()) {
			return;
		}

		if (draftReset && !confirmResetPassword()) {
			return;
		}

		const validationError = validatePending();
		if (validationError) {
			userError = [validationError];
			return;
		}

		saving = true;
		userError = undefined;
		try {
			for (const id of [...deleteUsers]) {
				await AdminService.deleteLocalAuthUser(id);
				deleteUsers.delete(id);
			}

			for (const [id, { password, requirePasswordChange }] of [...resetPassword]) {
				await AdminService.setLocalAuthUserPassword(id, password, requirePasswordChange);
				resetPassword.delete(id);
			}

			while (newUsers.length > 0) {
				const user = newUsers[0];
				await AdminService.createLocalAuthUser(
					user.email.trim(),
					user.password,
					user.requirePasswordChange
				);
				newUsers.shift();
			}
			await refreshUsers();
			close();
		} catch (err) {
			await refreshUsers(
				errorMessage(err, m.identity_access_auth_providers_local_auth_save_failed())
			);
		} finally {
			saving = false;
		}
	}

	// The API returns errors as {"error": "..."}; surface the message rather than the raw body.
	function errorMessage(err: unknown, fallback: string) {
		if (!(err instanceof Error)) return fallback;
		return parseErrorContent(err).message || fallback;
	}
</script>

<ResponsiveDialog
	bind:this={dialog}
	class={twMerge('md:w-xl', step === 'users' && 'md:max-h-[calc(100dvh-1rem)]')}
	onClose={handleDialogClose}
	{animate}
	disableClickOutside={required}
	hideClose={required}
>
	{#snippet titleContent()}
		{@render setupTitle()}
	{/snippet}

	{#if step === 'config'}
		<form class="flex flex-col gap-4 p-4 md:p-0" onsubmit={handleSubmit}>
			{#if configError}
				<div class="notification-error flex items-center gap-2">
					<CircleAlert class="text-error size-5 shrink-0" />
					<p class="text-sm font-light">{configError}</p>
				</div>
			{/if}

			<div class="notification-info text-xs">
				{m.identity_access_auth_providers_local_auth_provider_note()}
			</div>

			{#if !switchingProvider && !recovery}
				<div class="notification-info text-xs">
					{m.identity_access_auth_providers_local_auth_add_user_prefix()}<a
						class="link link-primary"
						href={resolve('/identity-access?view=users')}
						>{m.nav_identity_access()} → {m.identity_access_users_tab()}</a
					>{m.identity_access_auth_providers_local_auth_add_user_suffix()}
				</div>
			{/if}

			<div class="flex flex-col gap-1">
				<label for="local-auth-domains"
					>{m.identity_access_auth_providers_local_auth_allowed_domains()}</label
				>
				<span class="text-gray text-xs">
					{m.identity_access_auth_providers_local_auth_allowed_domains_hint()}
				</span>
				<MultiValueInput
					bind:value={domains}
					id="local-auth-domains"
					labels={{ '*': m.identity_access_auth_providers_local_auth_all_domains() }}
					class="text-input-filled"
					placeholder={m.identity_access_auth_providers_local_auth_enter_to_insert()}
					disabled={readonly}
				/>
			</div>

			<div class="flex justify-between">
				<div>
					{#if additionalActions}
						{@render additionalActions?.()}
					{/if}
				</div>
				{#if !readonly && (!configured || switchingProvider)}
					<button class="btn btn-primary" type="submit" disabled={configuring}>
						{#if configuring}
							<Loading class="size-4" />
						{:else}
							{m.core_continue()}
						{/if}
					</button>
				{:else if !readonly}
					<button class="btn btn-primary" type="submit" disabled={configuring}>
						{#if configuring}
							<Loading class="size-4" />
						{:else}
							{m.core_save()}
						{/if}
					</button>
				{/if}
			</div>
		</form>
	{:else if step === 'users'}
		<div class="flex flex-col gap-2 grow md:p-0 p-4">
			{#if !readonly && !bootstrap}
				<button
					class="text-link flex items-center gap-1 text-xs font-light"
					type="button"
					onclick={() => {
						configError = undefined;
						step = 'config';
					}}
				>
					<ArrowLeft class="size-3.5" />
					{m.identity_access_auth_providers_configuration()}
				</button>
			{/if}

			<p class="text-muted-content text-sm font-light">
				{#if bootstrap && users.length <= 1}
					{m.identity_access_auth_providers_local_auth_bootstrap_intro()}
				{:else}
					{m.identity_access_auth_providers_local_auth_users_intro()}
				{/if}
			</p>

			<p class="text-muted-content text-sm font-light">
				{m.identity_access_auth_providers_local_auth_provider_note()}
			</p>

			<form class="flex flex-col gap-4 grow max-w-full overflow-hidden" onsubmit={handleSave}>
				<div class="flex items-center justify-between gap-2">
					<h4 class="text-sm font-semibold">{m.identity_access_users_tab()}</h4>
					{#if !readonly && canAddUser}
						{@render addNewUserButton()}
					{/if}
				</div>

				{#if userError}
					<div class="notification-error flex items-center gap-2" role="alert">
						<CircleAlert class="text-error size-5 shrink-0" />
						<p class="text-sm font-light">{userError.join('\n')}</p>
					</div>
				{/if}

				{#if loadingUsers}
					<div class="flex justify-center py-4"><Loading class="size-5" /></div>
				{:else if canAddUser && users.length === 0 && newUsers.length === 0 && !draftingNewUser}
					<p class="text-muted-content py-2 text-center text-xs font-light">
						{m.identity_access_auth_providers_local_auth_no_users_prefix()}
						{@render addNewUserButton(
							'inline-block justify-items-center mx-1',
							m.identity_access_auth_providers_local_auth_create_new_user()
						)}
						{m.identity_access_auth_providers_local_auth_no_users_suffix()}
					</p>
				{:else}
					<ul class="flex flex-col gap-1">
						{#each users as user (user.id)}
							{@const isDeleted = deleteUsers.has(user.id)}
							{@const isDraftResetting = draftReset?.id === user.id}
							{@const hasPendingReset = resetPassword.has(user.id)}
							<li
								class="flex flex-col gap-2 py-2 border-base-300 dark:border-base-400 rounded-md border p-3"
								class:draft-shake={shakingReset && isDraftResetting}
							>
								<div class="flex items-center justify-between gap-2">
									<div class="flex min-w-0 items-center gap-2">
										<span
											class={twMerge(
												'truncate text-sm',
												isDeleted && 'text-muted-content line-through'
											)}
										>
											{user.email}
										</span>
										{#if user.requirePasswordChange && !isDeleted}
											<span class="badge badge-warning shrink-0 text-xs">
												{m.identity_access_auth_providers_local_auth_password_change_required()}
											</span>
										{/if}
									</div>
									{#if !readonly}
										<div class="flex shrink-0 items-center gap-1">
											{#if isDeleted}
												<IconButton
													tooltip={{
														text: m.identity_access_auth_providers_local_auth_undo_delete(),
														disablePortal: true
													}}
													disabled={saving}
													onclick={() => undoDelete(user)}
												>
													<Undo2 class="size-4" />
												</IconButton>
											{:else if isDraftResetting}
												<IconButton
													id={'reset-confirm-' + user.id}
													variant="primary"
													tooltip={{
														text: m.identity_access_auth_providers_local_auth_confirm_reset(),
														disablePortal: true
													}}
													disabled={saving}
													onclick={confirmResetPassword}
												>
													<Check class="size-4" />
												</IconButton>
												<IconButton
													variant="danger"
													tooltip={{
														text: m.identity_access_auth_providers_local_auth_cancel_reset(),
														disablePortal: true
													}}
													disabled={saving}
													onclick={cancelResetPassword}
												>
													<X class="size-4" />
												</IconButton>
											{:else}
												<IconButton
													tooltip={{
														text: hasPendingReset
															? m.identity_access_auth_providers_local_auth_edit_reset()
															: m.identity_access_auth_providers_local_auth_reset_password(),
														disablePortal: true
													}}
													disabled={saving}
													onclick={() => startResetPassword(user)}
												>
													<KeyRound class="size-4" />
												</IconButton>
												{#if !recovery}
													<IconButton
														variant="danger"
														tooltip={{
															text: m.identity_access_auth_providers_local_auth_delete_user(),
															disablePortal: true
														}}
														disabled={saving}
														onclick={() => markDeleted(user)}
													>
														<Trash2 class="size-4" />
													</IconButton>
												{/if}
											{/if}
										</div>
									{/if}
								</div>

								{#if isDeleted}
									<p class="text-muted-content text-xs">
										{m.identity_access_auth_providers_local_auth_marked_for_deletion()}
									</p>
								{:else if isDraftResetting && draftReset}
									<div class="flex flex-col gap-3">
										<label
											class="flex flex-col gap-1 text-sm font-light"
											for="reset-password-{user.id}"
										>
											{m.identity_access_auth_providers_local_auth_new_password()}
											<SensitiveInput
												name="reset-password-{user.id}"
												bind:value={draftReset.password}
												autocomplete="new-password"
												minlength={LOCAL_AUTH_MIN_PASSWORD_LENGTH}
												required
												disabled={saving}
												error={!!draftError}
												data1pIgnore={false}
												oninput={() => (draftError = undefined)}
												onkeydown={handleDraftResetKeydown}
											/>
											<span class="text-muted-content pt-0.5 text-xs">
												{m.identity_access_auth_providers_local_auth_password_hint({
													min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
												})}
											</span>
										</label>

										{#if !recovery}
											<label class="flex items-center gap-2 text-sm font-light">
												<input
													class="checkbox checkbox-sm"
													type="checkbox"
													disabled={saving}
													bind:checked={draftReset.requirePasswordChange}
												/>
												{m.identity_access_auth_providers_local_auth_require_change()}
											</label>
										{/if}

										{#if draftError}
											<p
												id={DRAFT_RESET_ERROR_ID}
												class="text-error text-xs font-light"
												role="alert"
											>
												{draftError}
											</p>
										{/if}
									</div>
								{:else if hasPendingReset}
									<p class="text-muted-content text-xs">
										{m.identity_access_auth_providers_local_auth_reset_pending()}
									</p>
								{/if}
							</li>
						{/each}

						{#each newUsers as user, i (user.email + String(i))}
							<li
								class="flex items-center justify-between gap-2 py-2 border-base-300 dark:border-base-400 rounded-md border p-3"
							>
								<span class="truncate text-sm">{user.email}</span>
								<IconButton
									variant="danger"
									tooltip={{ text: m.core_remove(), disablePortal: true }}
									disabled={saving}
									onclick={() => removeNewUser(i)}
								>
									<X class="size-4" />
								</IconButton>
							</li>
						{/each}
					</ul>

					{#if draftingNewUser}
						<div
							class="border-base-300 dark:border-base-400 mt-1 flex flex-col gap-3 rounded-md border p-3"
							class:draft-shake={shakingDraft}
						>
							<div class="flex items-center justify-between gap-2">
								<span class="text-sm font-medium"
									>{m.identity_access_auth_providers_local_auth_new_user()}</span
								>
								<div class="flex shrink-0 items-center gap-1">
									<IconButton
										id={DRAFT_CONFIRM_ID}
										variant="primary"
										tooltip={{ text: m.core_confirm(), disablePortal: true }}
										disabled={saving}
										onclick={confirmNewUser}
									>
										<Check class="size-4" />
									</IconButton>
									<IconButton
										variant="danger"
										tooltip={{ text: m.core_remove(), disablePortal: true }}
										disabled={saving}
										onclick={cancelDraftNewUser}
									>
										<X class="size-4" />
									</IconButton>
								</div>
							</div>

							<label class="flex flex-col gap-1 text-sm font-light" for={DRAFT_EMAIL_ID}>
								{m.common_email()}
								<input
									id={DRAFT_EMAIL_ID}
									class="text-input-filled"
									type="email"
									bind:value={draftEmail}
									autocomplete="off"
									required
									disabled={saving}
									oninput={() => (newUserError = undefined)}
									onkeydown={handleDraftNewUserKeydown}
									aria-invalid={newUserError ? 'true' : undefined}
									aria-describedby={newUserError ? NEW_USER_ERROR_ID : undefined}
									class:error={!!newUserError}
								/>
							</label>

							<label class="flex flex-col gap-1 text-sm font-light" for={DRAFT_PASSWORD_ID}>
								{m.common_password()}
								<SensitiveInput
									name={DRAFT_PASSWORD_ID}
									bind:value={draftPassword}
									autocomplete="new-password"
									minlength={LOCAL_AUTH_MIN_PASSWORD_LENGTH}
									oninput={() => (newUserError = undefined)}
									onkeydown={handleDraftNewUserKeydown}
									required
									disabled={saving}
									error={!!newUserError}
									data1pIgnore={false}
								/>
								<span class="text-muted-content pt-0.5 text-xs">
									{m.identity_access_auth_providers_local_auth_password_hint({
										min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
									})}
								</span>
							</label>

							<label class="flex items-center gap-2 text-sm font-light">
								<input
									class="checkbox checkbox-sm"
									type="checkbox"
									disabled={saving}
									bind:checked={draftRequirePasswordChange}
								/>
								{m.identity_access_auth_providers_local_auth_require_change()}
							</label>

							{#if newUserError}
								<p id={NEW_USER_ERROR_ID} class="text-error text-xs font-light" role="alert">
									{newUserError}
								</p>
							{/if}
						</div>
					{/if}
				{/if}

				<div class="flex grow"></div>

				<div
					class="sticky bottom-0 left-0 w-full border-base-300 dark:border-base-400 flex justify-end border-t pt-4"
				>
					{#if readonly}
						<button class="btn btn-primary" type="button" onclick={close}>{m.core_close()}</button>
					{:else}
						<button class="btn btn-primary" type="submit" disabled={saving || loadingUsers}>
							{#if saving}
								<Loading class="size-4" />
							{:else}
								{m.core_save()}
							{/if}
						</button>
					{/if}
				</div>
			</form>
		</div>
	{/if}
</ResponsiveDialog>

<ResponsiveDialog
	bind:this={createInitialUserDialog}
	class="w-xl"
	onClose={() => {
		initialUserDialogOpen = false;
		onClose?.(initialUserCount);
	}}
	{animate}
	disableClickOutside
	hideClose
>
	{#if initialUserDialogOpen}
		<LocalAuthInitialUserForm
			{provider}
			{readonly}
			{onConfigure}
			{additionalActions}
			onCreated={(count) => {
				initialUserCount = count;
				close();
			}}
		/>
	{/if}
</ResponsiveDialog>

{#snippet setupTitle()}
	<div class="flex items-center gap-2">
		{#if darkMode.isDark}
			{@const url = provider?.iconDark ?? provider?.icon}
			<img
				src={url}
				alt={provider?.name}
				class={twMerge('size-9 rounded-md p-1', !provider?.iconDark && 'bg-base-300')}
			/>
		{:else}
			<img src={provider?.icon} alt={provider?.name} class="bg-base-200 size-9 rounded-md p-1" />
		{/if}
		{m.identity_access_auth_providers_local_auth_set_up({ name: provider?.name ?? '' })}
	</div>
{/snippet}

{#snippet addNewUserButton(
	klass?: string,
	label = m.identity_access_auth_providers_local_auth_add_new_user()
)}
	<IconButton
		tooltip={{ text: label, disablePortal: true }}
		disabled={saving}
		onclick={addNewUser}
		variant="primary"
		class={klass}
	>
		<UserPlus class="size-4" />
	</IconButton>
{/snippet}

<style>
	@keyframes draft-shake {
		0%,
		100% {
			transform: translateX(0);
		}
		20% {
			transform: translateX(-4px);
		}
		40% {
			transform: translateX(4px);
		}
		60% {
			transform: translateX(-3px);
		}
		80% {
			transform: translateX(3px);
		}
	}

	.draft-shake {
		animation: draft-shake 0.35s ease-in-out;
	}

	@media (prefers-reduced-motion: reduce) {
		.draft-shake {
			animation: none;
		}
	}
</style>
