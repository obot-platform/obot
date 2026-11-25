<script lang="ts">
	import Layout from '$lib/components/Layout.svelte';
	import AccessControlRuleForm from '$lib/components/admin/AccessControlRuleForm.svelte';
	import { MCP_PUBLISHER_ALL_OPTION } from '$lib/constants';
	import {
		fetchMcpServerAndEntries,
		getPoweruserWorkspace,
		initMcpServerAndEntries
	} from '$lib/context/poweruserWorkspace.svelte';
	import { formOutcome } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import type { AccessControlRule } from '$lib/services';
	import { mcpServersAndEntries, notifications, profile } from '$lib/stores';
	import { onMount, untrack } from 'svelte';

	let { data } = $props();
	let accessControlRule = $derived(data.accessControlRule);
	const workspaceId = $derived(data.workspaceId);
	const isAdmin = $derived(profile.current.hasAdminAccess?.());

	function onUpdate(rule: AccessControlRule) {
		if (rule.id === accessControlRule?.id) {
			accessControlRule = rule;
		}
		notifications.add(formOutcome(rule.displayName, rule.id).updated, 'success');
	}

	if (!untrack(() => profile.current.hasAdminAccess?.())) {
		initMcpServerAndEntries();
	}

	onMount(() => {
		if (!isAdmin && workspaceId) {
			fetchMcpServerAndEntries(workspaceId);
		}
	});

	let title = $derived(accessControlRule?.displayName ?? m.mcps_access_policies_mcp_registry());
</script>

<Layout {title} showBackButton>
	{#if isAdmin}
		<AccessControlRuleForm
			{accessControlRule}
			{onUpdate}
			mcpEntriesContextFn={() => mcpServersAndEntries.current}
			readonly={profile.current.isAdminReadonly?.()}
			animate
		/>
	{:else}
		<AccessControlRuleForm
			{accessControlRule}
			{onUpdate}
			entity="workspace"
			id={workspaceId}
			mcpEntriesContextFn={getPoweruserWorkspace}
			all={MCP_PUBLISHER_ALL_OPTION}
			readonly={profile.current.isAdminReadonly?.()}
			animate
		/>
	{/if}
</Layout>

<svelte:head>
	<title>Obot | {title}</title>
</svelte:head>
