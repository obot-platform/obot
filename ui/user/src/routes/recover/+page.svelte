<script lang="ts">
	import Logo from '$lib/components/Logo.svelte';
	import { AUTH_PROVIDERS_VIEW_PATH } from '$lib/constants';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { UserService } from '$lib/services';
	import { replaceState, resolve } from '$lib/url';
	import { CircleAlert } from '@lucide/svelte';
	import { onMount } from 'svelte';

	let error = $state<string>();

	async function recover() {
		error = undefined;
		const grant = window.location.hash.slice(1);
		// Strip the grant before anything else can keep the URL.
		replaceState(window.location.pathname + window.location.search, {});

		if (!grant) {
			error = m.auth_recover_link_incomplete();
			return;
		}

		try {
			await UserService.exchangeRecoveryGrant(grant);
			// Load the auth providers in full, so every store starts over as the recovery session, and
			// replace this page in history, so Back doesn't return to it.
			window.location.replace(resolve(AUTH_PROVIDERS_VIEW_PATH));
		} catch {
			error = m.auth_recover_link_invalid();
		}
	}

	onMount(() => {
		recover();
		window.addEventListener('hashchange', recover);
		return () => window.removeEventListener('hashchange', recover);
	});
</script>

<svelte:head>
	<title>Obot | {m.auth_recover_page_title()}</title>
</svelte:head>

<div
	class="text-base-content dark:from-base-300 to-base-200 flex h-dvh w-full flex-col items-center justify-center bg-radial-[at_50%_50%] from-gray-50 dark:to-black"
>
	<div
		class="dark:border-base-400 dark:bg-base-200 bg-base-100 flex w-sm flex-col items-center gap-4 rounded-xl border border-transparent p-6 shadow-sm"
	>
		<Logo class="h-12" />
		<h1 class="text-center text-xl font-semibold">{m.auth_recover_heading()}</h1>
		{#if error}
			<div class="notification-error flex w-full items-center gap-2" role="alert">
				<CircleAlert class="text-error size-5 shrink-0" />
				<p class="text-sm font-light">{error}</p>
			</div>
			<p class="text-muted-content text-center text-sm font-light">
				{m.auth_recover_reissue()}
			</p>
		{:else}
			<Loading class="size-6" />
			<p class="text-muted-content text-center text-sm font-light">
				{m.auth_recover_verifying()}
			</p>
		{/if}
	</div>
</div>
