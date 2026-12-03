<script lang="ts">
	import Logo from '$lib/components/Logo.svelte';
	import { AUTH_PROVIDERS_VIEW_PATH } from '$lib/constants';
	import { parseErrorContent } from '$lib/errors';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { navigateTo } from '$lib/navigation';
	import { UserService } from '$lib/services';
	import { replaceState } from '$lib/url';
	import { CircleAlert } from '@lucide/svelte';
	import { onMount } from 'svelte';

	let grant = $state<string>();
	let error = $state<string>();
	let starting = $state(false);

	// Strip the grant from the URL.
	function readGrant() {
		const fragment = window.location.hash.slice(1);
		replaceState(window.location.pathname + window.location.search, {});
		if (!fragment) {
			if (!grant) {
				error = m.auth_recover_link_incomplete();
			}
			return;
		}
		grant = fragment;
		error = undefined;
	}

	// Post only on click so link scanners can't consume the grant.
	async function start() {
		if (!grant) return;
		starting = true;
		error = undefined;
		try {
			await UserService.exchangeRecoveryGrant(grant);
			navigateTo(AUTH_PROVIDERS_VIEW_PATH);
		} catch (err) {
			error = err instanceof Error ? parseErrorContent(err).message : m.auth_recover_failed();
			starting = false;
		}
	}

	onMount(() => {
		readGrant();
		window.addEventListener('hashchange', readGrant);
		return () => window.removeEventListener('hashchange', readGrant);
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
		{/if}
		{#if grant}
			<p class="text-muted-content text-center text-sm font-light">
				{m.auth_recover_description()}
			</p>
			<button class="btn btn-primary w-full" onclick={start} disabled={starting}>
				{#if starting}
					<Loading class="size-4" />
				{/if}
				{m.auth_recover_start()}
			</button>
		{/if}
	</div>
</div>
