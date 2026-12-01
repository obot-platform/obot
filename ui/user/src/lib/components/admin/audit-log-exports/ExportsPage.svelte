<script lang="ts">
	import { beforeNavigate } from '$app/navigation';
	import { page } from '$app/state';
	import { canManageAuditExports } from '$lib/auditlogs';
	import DotDotDot from '$lib/components/DotDotDot.svelte';
	import Layout from '$lib/components/Layout.svelte';
	import Search from '$lib/components/Search.svelte';
	import { PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { m } from '$lib/i18n';
	import {
		AdminService,
		type AuditLogExport,
		type AuditLogType,
		type ScheduledAuditLogExport
	} from '$lib/services';
	import { profile } from '$lib/stores';
	import { goto } from '$lib/url';
	import CreateAuditLogExportForm from './CreateAuditLogExportForm.svelte';
	import CreateScheduledExportForm from './CreateScheduleForm.svelte';
	import ExportsView from './ExportsView.svelte';
	import ScheduledExportsView from './ScheduledExportsView.svelte';
	import StorageCredentialsForm from './StorageCredentialsForm.svelte';
	import { Plus, Settings } from '@lucide/svelte';
	import { SvelteURL } from 'svelte/reactivity';
	import { fade, fly } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	// The exports page of one kind of audit log, at /audit-logs/<logType>/exports.
	interface Props {
		logType: AuditLogType;
		title: string;
		pageTitle: string;
	}

	let { logType, title, pageTitle }: Props = $props();

	type View = 'exports' | 'scheduled';
	const FORM_TYPES = ['export', 'scheduled', 'storage'] as const;
	type FormType = (typeof FORM_TYPES)[number];

	const RELOAD_DURATION_MS = 10 * 1000;
	const basePath = $derived(`/audit-logs/${logType}/exports`);

	// The view and the form follow the URL, so that the browser's back and forward buttons move between them.
	const view = $derived<View>(
		page.url.searchParams.get('view') === 'scheduled' ? 'scheduled' : 'exports'
	);
	const showForm = $derived(formType(page.url.searchParams.get('form')));
	let query = $state('');

	let exportsViewRef = $state<ExportsView>();
	let scheduledExportsViewRef = $state<ScheduledExportsView>();

	let isAdminReadonly = $derived(profile.current.isAdminReadonly?.());
	let canManage = $derived(canManageAuditExports(profile.current.groups));
	let createdExport = $state<AuditLogExport | null>(null);
	let setTimeoutIds: ReturnType<typeof setTimeout>[] = [];

	function formType(value: string | null): FormType | null {
		return FORM_TYPES.find((type) => type === value) ?? null;
	}

	beforeNavigate(cleanup);

	function cleanup() {
		setTimeoutIds.forEach(clearTimeout);
		setTimeoutIds = [];
	}

	// navigate goes to this page with the URL parameters in params set, or removed where they're null, and keeps the
	// others, such as the view to return to when a form closes.
	function navigate(
		params: Record<string, string | null>,
		options: Parameters<typeof goto>[1] = { replaceState: false }
	) {
		const url = new SvelteURL(page.url.toString());
		url.pathname = basePath;
		for (const [key, value] of Object.entries(params)) {
			if (value === null) {
				url.searchParams.delete(key);
			} else {
				url.searchParams.set(key, value);
			}
		}
		return goto(url, options);
	}

	function switchView(newView: View) {
		navigate({ view: newView }, { reset: false, replace: true });
	}

	async function reload() {
		if (view === 'exports') {
			return exportsViewRef?.reload?.(false);
		}

		return scheduledExportsViewRef?.reload?.(false);
	}

	async function reloadAndCheckExportStatus() {
		const exports = (await reload()) ?? [];
		const exp = exports.find((d) => d.id === createdExport?.id);

		if (
			createdExport &&
			exp &&
			'state' in exp &&
			(exp.state === createdExport.state || exp.state === 'running')
		) {
			cleanup();
			const id = setTimeout(() => {
				reloadAndCheckExportStatus();
			}, RELOAD_DURATION_MS);
			setTimeoutIds.push(id);
		}
	}

	async function openForm(form: FormType) {
		if (form !== 'storage' && !(await storageConfigured())) {
			navigate({ form: 'storage', next: form });
		} else {
			navigate({ form, next: null });
		}
	}

	// storageConfigured reports whether export storage is configured, which exports need. When that can't be read, the
	// storage form is shown first.
	async function storageConfigured() {
		try {
			return Boolean((await AdminService.getStorageCredentials()).provider);
		} catch (error) {
			console.error('Failed to get storage credentials:', error);
			return false;
		}
	}

	function closeForm() {
		navigate({ form: null, next: null });
	}

	async function handleFormSuccess(item?: AuditLogExport | ScheduledAuditLogExport) {
		createdExport = item && 'startTime' in item ? { ...item } : null;
		await navigate({ form: null, next: null });

		if (createdExport) {
			const id = setTimeout(() => {
				reloadAndCheckExportStatus();
			}, 1000);
			setTimeoutIds.push(id);
		}
	}

	function handleStorageSuccess() {
		navigate({ form: formType(page.url.searchParams.get('next')), next: null });
	}

	const duration = PAGE_TRANSITION_DURATION;
</script>

<Layout showBackButton {title}>
	<div class="flex min-h-full flex-col gap-8" in:fade>
		{#if canManage && showForm}
			{@render formScreen()}
		{:else}
			{@render mainContent()}
		{/if}
	</div>

	{#snippet rightNavActions()}
		<div class="flex gap-2">
			{#if canManage && !isAdminReadonly}
				<button
					class="btn btn-secondary flex items-center gap-1 text-sm font-normal"
					onclick={() => openForm('storage')}
				>
					<Settings class="size-4" />
					{m.audit_usage_audit_logs_configure_storage()}
				</button>
			{/if}
			{#if canManage}
				{@render addButton()}
			{/if}
		</div>
	{/snippet}
</Layout>

{#snippet mainContent()}
	<div
		class="flex min-h-full flex-col"
		in:fly={{ x: 100, delay: duration, duration }}
		out:fly={{ x: -100, duration }}
	>
		<div class="bg-base-200 dark:bg-base-100 sticky top-16 left-0 z-20 w-full pb-1">
			<div class="mb-2">
				<Search
					class="dark:bg-base-200 dark:border-base-400 bg-base-100 border border-transparent shadow-sm"
					onChange={(val) => (query = val)}
					placeholder={view === 'exports'
						? m.audit_usage_audit_logs_search_exports()
						: m.audit_usage_audit_logs_search_schedules()}
				/>
			</div>
		</div>

		<div class="dark:bg-base-300 bg-base-100 rounded-t-md shadow-sm">
			<div class="flex">
				<button
					class={twMerge('page-tab', view === 'exports' && 'page-tab-active')}
					onclick={() => switchView('exports')}
				>
					{m.audit_usage_audit_logs_tab_exports()}
				</button>
				<button
					class={twMerge('page-tab', view === 'scheduled' && 'page-tab-active')}
					onclick={() => switchView('scheduled')}
				>
					{m.audit_usage_audit_logs_tab_export_schedules()}
				</button>
			</div>

			{#if view === 'exports'}
				<ExportsView bind:this={exportsViewRef} {query} {logType} />
			{:else if view === 'scheduled'}
				<ScheduledExportsView
					bind:this={scheduledExportsViewRef}
					{query}
					readonly={isAdminReadonly}
					{logType}
				/>
			{/if}
		</div>
	</div>
{/snippet}

{#snippet formScreen()}
	<div class="flex flex-col gap-6" in:fly={{ x: 100, delay: duration, duration }}>
		{#if showForm === 'export'}
			<CreateAuditLogExportForm onCancel={closeForm} onSubmit={handleFormSuccess} {logType} />
		{:else if showForm === 'scheduled'}
			<CreateScheduledExportForm onCancel={closeForm} onSubmit={handleFormSuccess} {logType} />
		{:else if showForm === 'storage'}
			<StorageCredentialsForm onCancel={closeForm} onSubmit={handleStorageSuccess} />
		{/if}
	</div>
{/snippet}

{#snippet addButton()}
	<DotDotDot class="btn btn-block btn-primary w-full text-sm md:w-fit" placement="bottom">
		{#snippet icon()}
			<span class="flex items-center justify-center gap-1">
				<Plus class="size-4" />
				{m.audit_usage_audit_logs_add_export()}
			</span>
		{/snippet}
		<button class="menu-button" onclick={() => openForm('export')}>
			{m.audit_usage_audit_logs_create_one_time_export()}
		</button>
		<button class="menu-button" onclick={() => openForm('scheduled')}>
			{m.audit_usage_audit_logs_create_export_schedule()}
		</button>
	</DotDotDot>
{/snippet}

<svelte:head>
	<title>{pageTitle}</title>
</svelte:head>
