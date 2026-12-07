<script lang="ts">
	import Layout from '$lib/components/Layout.svelte';
	import AccessControlRuleForm from '$lib/components/admin/AccessControlRuleForm.svelte';
	import { formOutcome } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import type { AccessControlRule } from '$lib/services';
	import { mcpServersAndEntries, profile, notifications } from '$lib/stores';

	let { data } = $props();
	let accessControlRule = $derived(data.accessControlRule);
	const workspaceId = $derived(data.workspaceId);

	let title = $derived(accessControlRule?.displayName ?? m.mcps_access_policies_mcp_registry());

	function onUpdate(rule: AccessControlRule) {
		if (rule.id === accessControlRule?.id) {
			accessControlRule = rule;
		}
		notifications.add(formOutcome(rule.displayName, rule.id).updated, 'success');
	}
</script>

<Layout {title} showBackButton>
	<AccessControlRuleForm
		{accessControlRule}
		{onUpdate}
		entity="workspace"
		id={workspaceId}
		mcpEntriesContextFn={() => mcpServersAndEntries.current}
		readonly={profile.current.isAdminReadonly?.()}
		isAdminView
		animate
	/>
</Layout>

<svelte:head>
	<title>Obot | {title}</title>
</svelte:head>
