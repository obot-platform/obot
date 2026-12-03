<script lang="ts">
	import { m } from '$lib/i18n';
	import { navigateTo } from '$lib/navigation';
	import { UserService } from '$lib/services';
	import { profile, userDeviceSettings } from '$lib/stores';
	import { formatTime } from '$lib/time';
	import { LifeBuoy } from '@lucide/svelte';

	let finishing = $state(false);
	let endTime = $derived(
		profile.current.recoverySessionExpiresAt
			? formatTime(profile.current.recoverySessionExpiresAt, userDeviceSettings.timeFormat)
			: ''
	);

	async function finish() {
		finishing = true;
		try {
			await UserService.finishRecovery();
			navigateTo('/');
		} catch {
			finishing = false;
		}
	}
</script>

<div class="bg-base-100 w-full min-h-8.5">
	<div
		class="bg-warning/15 text-base-content w-full py-2 px-4 flex items-center justify-center gap-2"
		role="status"
	>
		<LifeBuoy class="size-4 shrink-0" />
		<p class="text-xs max-w-2xl">
			{m.auth_recovery_session_bar({ email: profile.current.email, time: endTime })}
		</p>
		<button class="btn btn-xs btn-primary shrink-0" onclick={finish} disabled={finishing}>
			{m.auth_recovery_finish()}
		</button>
	</div>
</div>
