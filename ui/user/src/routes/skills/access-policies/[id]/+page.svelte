<script lang="ts">
	import Layout from '$lib/components/Layout.svelte';
	import SkillAccessPolicyForm from '$lib/components/admin/SkillAccessPolicyForm.svelte';
	import { PAGE_TRANSITION_DURATION } from '$lib/constants.js';
	import { formOutcome } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import type { SkillAccessPolicy } from '$lib/services';
	import { profile, notifications } from '$lib/stores';
	import { fly } from 'svelte/transition';

	let { data } = $props();
	let skillAccessPolicy = $derived(data.skillAccessPolicy);
	const duration = PAGE_TRANSITION_DURATION;

	let title = $derived(skillAccessPolicy?.displayName ?? m.skills_access_policy_fallback_title());

	function onUpdate(policy: SkillAccessPolicy) {
		if (policy.id === skillAccessPolicy?.id) {
			skillAccessPolicy = policy;
		}
		notifications.add(formOutcome(policy.displayName, policy.id).updated, 'success');
	}
</script>

<Layout {title} showBackButton>
	<div class="h-full w-full" in:fly={{ x: 100, duration }} out:fly={{ x: -100, duration }}>
		<SkillAccessPolicyForm
			{skillAccessPolicy}
			{onUpdate}
			readonly={profile.current.isAdminReadonly?.()}
		/>
	</div>
</Layout>

<svelte:head>
	<title>Obot | {title}</title>
</svelte:head>
