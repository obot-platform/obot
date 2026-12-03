<script lang="ts">
	import ResponsiveDialog from '$lib/components/ResponsiveDialog.svelte';
	import { m } from '$lib/i18n';
	import type { RecoveryGrant } from '$lib/services/admin/types';
	import { userDeviceSettings } from '$lib/stores';
	import { formatLogTimestamp } from '$lib/time';
	import { X } from '@lucide/svelte';

	interface Props {
		grants: RecoveryGrant[];
		onDismiss: () => void;
	}

	let { grants, onDismiss }: Props = $props();
	let dialog = $state<ReturnType<typeof ResponsiveDialog>>();
</script>

<div class="bg-base-100 w-full min-h-8.5">
	<div
		class="bg-warning/15 text-base-content w-full py-2 px-4 flex items-center justify-center gap-2"
		role="status"
	>
		<p class="text-xs max-w-2xl">{m.auth_recovery_used_banner()}</p>
		<button class="btn btn-xs btn-primary shrink-0" type="button" onclick={() => dialog?.open()}>
			{m.auth_recovery_used_details()}
		</button>
		<button
			class="btn btn-circle hover:text-base-content btn-xs w-fit h-fit p-0.5 dark:hover:bg-base-400"
			onclick={onDismiss}
			type="button"
			aria-label={m.auth_recovery_used_dismiss()}
		>
			<X class="size-3" />
		</button>
	</div>
</div>

<ResponsiveDialog
	bind:this={dialog}
	class="w-full p-4 md:max-w-3xl"
	title={m.auth_recovery_used_dialog_title()}
>
	<div class="m-4 flex flex-col gap-3 text-sm md:m-0">
		<p class="text-muted-content font-light">{m.auth_recovery_used_dialog_description()}</p>
		<table class="table table-sm">
			<thead>
				<tr>
					<th>{m.auth_recovery_used_time()}</th>
					<th>{m.auth_recovery_used_email()}</th>
					<th>{m.auth_recovery_used_issuer()}</th>
					<th>{m.auth_recovery_used_reason()}</th>
				</tr>
			</thead>
			<tbody>
				{#each grants as grant (grant.id)}
					<tr>
						<td class="whitespace-nowrap"
							>{formatLogTimestamp(grant.exchangedAt, userDeviceSettings.timeFormat)}</td
						>
						<td>{grant.email}</td>
						<td>{grant.actor}</td>
						<td>{grant.reason}</td>
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
</ResponsiveDialog>
