<script lang="ts">
	import Layout from '$lib/components/Layout.svelte';
	import { m } from '$lib/i18n';
	import { profile } from '$lib/stores/index.js';
	import ProfileForm from '../ProfileForm.svelte';

	let { data } = $props();
	let modelAccessPolicy = $derived(data.modelAccessPolicy);

	let readonly = $derived(profile.current.isAdminReadonly?.());
	let title = $derived(modelAccessPolicy?.displayName ?? m.models_profiles_new());
</script>

<Layout {title} showBackButton>
	{#key modelAccessPolicy?.id}
		<ProfileForm
			{modelAccessPolicy}
			{readonly}
			onUpdate={(updatedProfile) => {
				if (updatedProfile.id === modelAccessPolicy?.id) {
					modelAccessPolicy = updatedProfile;
				}
			}}
		/>
	{/key}
</Layout>

<svelte:head>
	<title>Obot | {title}</title>
</svelte:head>
