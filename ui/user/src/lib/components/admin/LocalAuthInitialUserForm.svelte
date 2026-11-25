<script lang="ts">
	import Form from '$lib/components/form/Form.svelte';
	import { defineForm, stringField } from '$lib/components/form/defineForm';
	import { LOCAL_AUTH_MIN_PASSWORD_LENGTH } from '$lib/constants';
	import { parseErrorContent } from '$lib/errors';
	import type { FormValidation } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { AdminService, type AuthProvider } from '$lib/services';
	import { darkMode } from '$lib/stores';
	import { CircleAlert } from '@lucide/svelte';
	import type { Snippet } from 'svelte';
	import { onMount } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	const DOMAINS_KEY = 'OBOT_AUTH_PROVIDER_EMAIL_DOMAINS';
	const INITIAL_EMAIL_ID = 'initial-user-email';
	const INITIAL_PASSWORD_ID = 'initial-user-password';
	const INITIAL_PASSWORD_CONFIRM_ID = 'initial-user-password-confirm';
	const INITIAL_USER_ERROR_ID = 'local-auth-initial-user-error';
	const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+$/;

	interface Props {
		provider?: AuthProvider;
		readonly?: boolean;
		onConfigure: (form: Record<string, string>) => Promise<string | undefined>;
		onCreated?: (userCount: number, email?: string) => void;
		onSubmitOwner?: (email: string, password: string) => Promise<string | undefined>;
		additionalActions?: Snippet;
	}

	const { provider, readonly, onConfigure, onCreated, onSubmitOwner, additionalActions }: Props =
		$props();

	type InitialUserDraft = { email: string; password: string; confirm: string };

	let configuring = $state(false);
	let configError = $state<string>();
	let saving = $state(false);
	let draft = $state<InitialUserDraft>({ email: '', password: '', confirm: '' });
	let initialUserError = $state<string>();
	let created = false;
	let userCount = $state(0);
	let configurePromise: Promise<boolean> | undefined;

	onMount(() => {
		configurePromise = provider?.configured ? Promise.resolve(true) : autoConfigure();
	});

	async function autoConfigure(): Promise<boolean> {
		configuring = true;
		configError = undefined;
		try {
			const err = await onConfigure({ [DOMAINS_KEY]: '*' });
			if (err) {
				configError = err;
				return false;
			}
			return true;
		} finally {
			configuring = false;
		}
	}

	async function ensureConfigured(): Promise<boolean> {
		if (configurePromise) {
			const ok = await configurePromise;
			if (ok) return true;
		}
		configurePromise = autoConfigure();
		return configurePromise;
	}

	const SERVER_ERROR_FIELDS = ['email', 'password', 'confirm'] as const;
	let formValidation: FormValidation<string> | undefined;

	function serverErrorId() {
		return initialUserError ? INITIAL_USER_ERROR_ID : undefined;
	}

	function clearServerError() {
		initialUserError = undefined;
		for (const key of SERVER_ERROR_FIELDS) formValidation?.setExternal(key);
	}

	const layout = defineForm<InitialUserDraft>([
		stringField('email', {
			label: () => m.common_email(),
			required: true,
			domId: INITIAL_EMAIL_ID,
			inputType: 'email',
			autocomplete: 'email',
			autocapitalize: 'none',
			autocorrect: 'off',
			spellcheck: false,
			onInput: clearServerError,
			describedBy: serverErrorId,
			validate: (email) => {
				const value = email.trim();
				if (!value) return m.core_value_required({ field: m.common_email() });
				if (!EMAIL_PATTERN.test(value)) {
					return m.identity_access_auth_providers_local_auth_email_invalid();
				}
			}
		}),
		stringField('password', {
			label: () => m.common_password(),
			required: true,
			sensitive: true,
			domId: INITIAL_PASSWORD_ID,
			autocomplete: 'new-password',
			minlength: LOCAL_AUTH_MIN_PASSWORD_LENGTH,
			data1pIgnore: false,
			hint: () =>
				m.identity_access_auth_providers_local_auth_initial_user_password_min_required({
					min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
				}),
			onInput: clearServerError,
			describedBy: serverErrorId,
			validate: (password) => {
				if (!password) return m.core_value_required({ field: m.common_password() });
				if (password.length < LOCAL_AUTH_MIN_PASSWORD_LENGTH) {
					return m.identity_access_auth_providers_local_auth_password_min({
						min: LOCAL_AUTH_MIN_PASSWORD_LENGTH
					});
				}
			}
		}),
		stringField('confirm', {
			label: () => m.identity_access_auth_providers_local_auth_initial_user_confirm_password(),
			required: true,
			sensitive: true,
			domId: INITIAL_PASSWORD_CONFIRM_ID,
			autocomplete: 'new-password',
			minlength: LOCAL_AUTH_MIN_PASSWORD_LENGTH,
			data1pIgnore: false,
			onInput: clearServerError,
			describedBy: serverErrorId,
			validate: (confirm, root) => {
				if (!confirm)
					return m.core_value_required({
						field: m.identity_access_auth_providers_local_auth_initial_user_confirm_password()
					});
				if (root.password !== confirm) {
					return m.identity_access_auth_providers_local_auth_initial_user_passwords_mismatch();
				}
			}
		})
	]);

	function errorMessage(err: unknown, fallback: string) {
		if (!(err instanceof Error)) return fallback;
		return parseErrorContent(err).message || fallback;
	}

	async function handleCreateInitialUser(validation: FormValidation<string>) {
		formValidation = validation;
		try {
			await createInitialUser();
		} finally {
			for (const key of SERVER_ERROR_FIELDS) {
				validation.setExternal(key, initialUserError && !created ? true : undefined);
			}
		}
	}

	async function createInitialUser() {
		if (readonly || saving) {
			if (readonly) onCreated?.(userCount);
			return;
		}

		const email = draft.email.trim();
		initialUserError = undefined;

		saving = true;
		initialUserError = undefined;
		created = false;
		try {
			if (!(await ensureConfigured())) {
				saving = false;
				return;
			}

			initialUserError = await (onSubmitOwner ?? createUser)(email, draft.password);
		} catch (err) {
			initialUserError = errorMessage(
				err,
				m.identity_access_auth_providers_local_auth_initial_user_create_failed()
			);
		}

		if (initialUserError || !onSubmitOwner) saving = false;
	}

	async function createUser(email: string, password: string): Promise<string | undefined> {
		await AdminService.createLocalAuthUser(email, password, false);
		created = true;

		let error: string | undefined;
		try {
			userCount = (await AdminService.listLocalAuthUsers()).length;
		} catch (err) {
			error = errorMessage(
				err,
				m.identity_access_auth_providers_local_auth_initial_user_list_failed()
			);
			userCount = 1;
		}
		onCreated?.(userCount, email);
		return error;
	}
</script>

<div class="mb-4 flex items-center gap-2">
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
	<h2 class="text-lg font-semibold">
		{m.identity_access_auth_providers_local_auth_initial_user_title()}
	</h2>
</div>

<div class="notification-info mb-4 flex flex-col items-start gap-1">
	<div class="flex items-center gap-1">
		<p class="text-sm font-semibold">
			{m.identity_access_auth_providers_local_auth_initial_user_intro()}
		</p>
	</div>
	<div>
		<p class="text-xs font-light">
			{m.identity_access_auth_providers_local_auth_initial_user_other_providers()}
		</p>
	</div>
</div>

<Form
	data={draft}
	{layout}
	{saving}
	checkOnSubmit={() => !readonly}
	onSave={handleCreateInitialUser}
>
	{#snippet body(fields)}
		{#if configError}
			<div class="notification-error flex items-center gap-2" role="alert">
				<CircleAlert class="text-error size-5 shrink-0" />
				<p class="text-sm font-light">{configError}</p>
			</div>
		{/if}
		{@render fields()}
		<p
			id={INITIAL_USER_ERROR_ID}
			class="text-error min-h-4 text-xs font-light"
			role={initialUserError ? 'alert' : undefined}
			aria-hidden={initialUserError ? undefined : true}
		>
			{initialUserError ?? ''}
		</p>
	{/snippet}
	{#snippet footer(_validation)}
		<div class="flex justify-between">
			<div>
				{#if additionalActions}
					{@render additionalActions?.()}
				{/if}
			</div>
			<button class="btn btn-primary" type="submit" disabled={saving || configuring}>
				{#if saving}
					<Loading class="size-4" />
				{:else}
					{m.core_continue()}
				{/if}
			</button>
		</div>
	{/snippet}
</Form>
