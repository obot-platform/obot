<script lang="ts">
	import { PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { AdminService } from '$lib/services';
	import { userRoleOptions } from '$lib/services/admin/constants';
	import { Role } from '$lib/services/admin/types';
	import { profile } from '$lib/stores/index.js';
	import { untrack } from 'svelte';
	import { fade } from 'svelte/transition';

	const duration = PAGE_TRANSITION_DURATION;

	let { defaultUsersRole }: { defaultUsersRole: number | undefined } = $props();
	let showSaved = $state(false);
	let savedRole = $state(untrack(() => defaultUsersRole ?? Role.BASIC));
	let draftRole = $state(untrack(() => savedRole));
	let saving = $state(false);
	let timeout = $state<ReturnType<typeof setTimeout>>();

	const addOnMask = Role.AUDITOR | Role.ADMIN_READONLY;
	const baseRole = $derived(draftRole & ~addOnMask);
	const isOwner = $derived(profile.current.isOwner?.());
	const requiresOwner = $derived(!isOwner && Boolean(savedRole & (Role.OWNER | Role.AUDITOR)));
	const canEdit = $derived(!requiresOwner && !profile.current.isAdminReadonly?.());
	const baseIncludesAdmin = $derived(Boolean(baseRole & (Role.ADMIN | Role.OWNER)));
	const roleOptions = $derived(
		isOwner || baseRole === Role.OWNER
			? [
					...userRoleOptions,
					{
						id: Role.OWNER,
						label: m.core_role_owner(),
						description: m.identity_access_roles_owner_description()
					}
				]
			: userRoleOptions
	);

	function selectBaseRole(role: number) {
		const addOns = role & (Role.ADMIN | Role.OWNER) ? Role.AUDITOR : addOnMask;
		draftRole = role | (draftRole & addOns);
	}

	function setAddOn(role: number, checked: boolean) {
		draftRole = checked ? draftRole | role : draftRole & ~role;
	}

	async function handleSave() {
		if (timeout) {
			clearTimeout(timeout);
		}

		saving = true;
		try {
			await AdminService.updateDefaultUsersRoleSettings(draftRole);
			savedRole = draftRole;
		} finally {
			saving = false;
		}
		showSaved = true;
		timeout = setTimeout(() => {
			showSaved = false;
		}, 3000);
	}
</script>

<div class="mb-4 w-full flex h-dvh min-h-full flex-col gap-8" in:fade={{ duration }}>
	<div class="paper">
		<div class="flex gap-6">
			<div class="flex grow flex-col gap-4">
				<div class="flex flex-col gap-1">
					<h4 class="text-lg font-semibold">{m.identity_access_roles_default_user_role()}</h4>
					<p class="text-muted-content text-sm font-light">
						{m.identity_access_roles_default_user_role_description()}
					</p>

					{#if requiresOwner}
						<p class="text-muted-content text-sm">
							{m.identity_access_roles_default_requires_owner()}
						</p>
					{/if}

					<fieldset class="mt-4 flex flex-col gap-4" disabled={!canEdit || saving}>
						{#each roleOptions as role (role.id)}
							<label class="flex items-center gap-4" for={`role-${role.id}`}>
								<input
									type="radio"
									name="role"
									id={`role-${role.id}`}
									value={role.id}
									checked={baseRole === role.id}
									onchange={() => selectBaseRole(role.id)}
								/>
								<div class="flex flex-col">
									<p class="text-sm font-medium">{role.label}</p>
									<p class="text-muted-content text-sm font-light">{role.description}</p>
								</div>
							</label>
						{/each}

						<label class="flex items-center gap-4" for="default-readonly-admin">
							<input
								type="checkbox"
								id="default-readonly-admin"
								checked={Boolean(draftRole & Role.ADMIN_READONLY)}
								disabled={baseIncludesAdmin}
								onchange={(event) => setAddOn(Role.ADMIN_READONLY, event.currentTarget.checked)}
							/>
							<span class="flex flex-col">
								<span class="text-sm font-medium">{m.core_role_admin_readonly()}</span>
								<span class="text-muted-content text-sm font-light">
									{baseIncludesAdmin
										? m.identity_access_roles_readonly_admin_redundant()
										: m.core_role_admin_readonly_description()}
								</span>
							</span>
						</label>

						{#if isOwner}
							<label class="flex items-center gap-4" for="default-auditor">
								<input
									type="checkbox"
									id="default-auditor"
									checked={Boolean(draftRole & Role.AUDITOR)}
									onchange={(event) => setAddOn(Role.AUDITOR, event.currentTarget.checked)}
								/>
								<span class="flex flex-col">
									<span class="text-sm font-medium">{m.core_role_auditor()}</span>
									<span class="text-muted-content text-sm font-light">
										{baseIncludesAdmin || Boolean(draftRole & Role.ADMIN_READONLY)
											? m.identity_access_users_auditor_description()
											: m.identity_access_users_auditor_readonly_description()}
									</span>
								</span>
							</label>
						{/if}
					</fieldset>
				</div>
			</div>
		</div>
	</div>

	<div class="flex grow"></div>

	{#if canEdit}
		<div
			class="bg-base-200 dark:bg-base-100 sticky bottom-0 left-0 flex w-[calc(100%+2em)] -translate-x-4 justify-end gap-4 p-4 md:w-[calc(100%+4em)] md:-translate-x-8 md:px-8"
		>
			{#if showSaved}
				<span
					in:fade={{ duration: 200 }}
					class="text-muted-content flex min-h-10 items-center px-4 text-sm font-extralight"
				>
					{m.core_changes_saved()}
				</span>
			{/if}

			<button
				class="btn btn-secondary hover:bg-base-400 flex items-center gap-1 bg-transparent"
				disabled={saving}
				onclick={() => {
					draftRole = savedRole;
				}}
			>
				{m.core_reset_page()}
			</button>
			<button
				class="btn btn-primary flex items-center gap-1"
				disabled={saving}
				onclick={handleSave}
			>
				{#if saving}
					<Loading class="size-4" />
				{:else}
					{m.core_save()}
				{/if}
			</button>
		</div>
	{/if}
</div>
