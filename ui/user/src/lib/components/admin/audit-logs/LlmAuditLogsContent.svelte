<script lang="ts">
	import { afterNavigate } from '$app/navigation';
	import { page } from '$app/state';
	import { columnResize } from '$lib/actions/resize';
	import {
		buildPillSearchParamFilters,
		buildSearchParamFiltersArray,
		auditLogActorKindLabel,
		auditLogAgentActorLabel,
		auditLogOnBehalfOf,
		auditLogAgentID,
		getAuditLogAPIKeyFilterOptionLabel,
		isAuditLogAPIKeyFilterOption
	} from '$lib/auditlogs';
	import type { DateRange } from '$lib/components/Calendar.svelte';
	import FilterPills from '$lib/components/FilterPills.svelte';
	import Search from '$lib/components/Search.svelte';
	import AuditLogCalendar from '$lib/components/admin/audit-logs/AuditLogCalendar.svelte';
	import IncludeOnBehalfOfToggle from '$lib/components/admin/audit-logs/IncludeOnBehalfOfToggle.svelte';
	import LlmAuditLogsTable from '$lib/components/admin/audit-logs/LlmAuditLogsTable.svelte';
	import { setVirtualPageData } from '$lib/components/ui/virtual-page/context';
	import { isAbortError } from '$lib/errors';
	import { m } from '$lib/i18n';
	import { parseMultiValue } from '$lib/multiValue';
	import { createAgentLookup } from '$lib/runes/agentLookup.svelte';
	import {
		AdminService,
		UserService,
		type LLMAuditLog,
		type AuditLogAPIKeyFilterOption,
		type LLMAuditLogURLFilters,
		type OrgUser
	} from '$lib/services';
	import { agentDisplayName, parseAgentActor } from '$lib/services/agent-identities/helpers';
	import type { PaginatedResponse } from '$lib/services/http';
	import { profile, responsive } from '$lib/stores';
	import { goto, replaceState } from '$lib/url';
	import { getUserDisplayName, withDisabledMarker } from '$lib/utils';
	import FiltersDrawer from '../filters-drawer/FiltersDrawer.svelte';
	import AuditLogTableSkeleton from './AuditLogTableSkeleton.svelte';
	import LlmAuditLogDetails, { type LlmAuditLogDetail } from './LlmAuditLogDetails.svelte';
	import { Captions, ChevronLeft, ChevronRight, CircleAlert, Funnel } from '@lucide/svelte';
	import { endOfDay, set, subDays } from 'date-fns';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		apiKeyId?: string | null;
		startTime?: Date | null;
		endTime?: Date | null;
	}

	let { apiKeyId, startTime: startTimeOverride, endTime: endTimeOverride }: Props = $props();
	const hasDateRangeOverride = $derived(Boolean(startTimeOverride && endTimeOverride));

	type SupportedFilter = keyof LLMAuditLogURLFilters;
	const supportedFilters: SupportedFilter[] = [
		'api_key_id',
		'user_id',
		// The users agents acted for: with an agent as the user, what that agent requested for them.
		'on_behalf_of',
		'actor_kind',
		'client_session_id',
		'hide_models_requests',
		'model_provider',
		'outcome',
		'request_path',
		'response_status',
		'served_provider',
		'target_model',
		'user_agent'
	];
	const pageLimit = 1000;

	let loading = $state(true);
	let fetchError = $state<string | null>(null);
	let response = $state<PaginatedResponse<LLMAuditLog>>();
	let pageIndex = $state(0);
	let users = $state<OrgUser[]>([]);
	// Agents are named by an admin-only API, and the rows carry their names for everyone else.
	const agents = createAgentLookup(() => Boolean(profile.current.hasAdminAccess?.()));
	let apiKeyFilterOptions = $state<Record<string, AuditLogAPIKeyFilterOption>>({});
	let showFilters = $state(false);
	let rightSidebar = $state<HTMLDivElement>();
	let selectedAuditLog = $state<LlmAuditLogDetail>();
	const isApiKeyScoped = $derived(Boolean(apiKeyId));

	const total = $derived(response?.total ?? 0);
	const numberOfPages = $derived(Math.ceil(total / pageLimit));
	const isReachedMin = $derived(pageIndex <= 0);
	const isReachedMax = $derived(pageIndex >= numberOfPages - 1);

	let query = $derived(page.url.searchParams.get('query') ?? '');
	let usersMap = $derived(new Map(users.map((user) => [user.id, user])));

	const DEFER_THRESHOLD = 500;
	let displayTableData = $state<LLMAuditLog[]>([]);
	$effect(() => {
		const items = response?.items ?? [];
		const threshold = DEFER_THRESHOLD;

		if (items.length <= threshold) {
			displayTableData = items;
			return;
		}

		displayTableData = [];
		if (typeof requestIdleCallback !== 'undefined') {
			const id = requestIdleCallback(
				() => {
					displayTableData = items;
				},
				{ timeout: 200 }
			);
			return () => cancelIdleCallback(id);
		}
		const id = setTimeout(() => {
			displayTableData = items;
		}, 0);
		return () => clearTimeout(id);
	});

	$effect(() => {
		setVirtualPageData(displayTableData);
	});

	const pageOffset = $derived(pageIndex * pageLimit);

	const searchParamFiltersAsArray = $derived(
		buildSearchParamFiltersArray<LLMAuditLogURLFilters>(supportedFilters, {
			hide_models_requests: 'true'
		})
	);
	const searchParamFilters = $derived.by<LLMAuditLogURLFilters>(() => {
		return searchParamFiltersAsArray.reduce(
			(acc, [key, value]) => {
				acc[key!] = value;
				return acc;
			},
			{} as Record<string, unknown>
		);
	});

	const propsFilters = $derived.by(() => {
		if (!apiKeyId) return {} as Partial<LLMAuditLogURLFilters>;
		return { api_key_id: apiKeyId } as Partial<LLMAuditLogURLFilters>;
	});
	const propsFiltersKeys = $derived(new Set(Object.keys(propsFilters)));

	const pillsSearchParamFilters = $derived(
		buildPillSearchParamFilters<LLMAuditLogURLFilters>(
			searchParamFiltersAsArray,
			propsFilters,
			propsFiltersKeys
		)
	);
	const hasFilterPills = $derived(Object.keys(pillsSearchParamFilters).length > 0);

	// Requests that agents made for a user are only listed with the user when asked for, and only a filter on a user
	// can ask: an agent has none.
	const hasUserFilter = $derived(
		parseMultiValue(pillsSearchParamFilters.user_id).some((id) => !parseAgentActor(id))
	);
	const includeOnBehalfOf = $derived(
		hasUserFilter && page.url.searchParams.get('include_on_behalf_of') === 'true'
	);

	const timeRangeFilters = $derived.by(() => {
		if (startTimeOverride && endTimeOverride) {
			return { startTime: startTimeOverride, endTime: endTimeOverride };
		}

		const startParam = page.url.searchParams.get('start_time');
		const endParam = page.url.searchParams.get('end_time');
		const endTime = set(new Date(endParam || new Date()), { milliseconds: 0, seconds: 59 });
		const startTime = startParam
			? set(new Date(startParam), { milliseconds: 0, seconds: 0 })
			: set(subDays(endTime, 7), { milliseconds: 0, seconds: 0 });

		return { startTime, endTime };
	});

	const filters = $derived<LLMAuditLogURLFilters>({
		...pillsSearchParamFilters,
		...propsFilters,
		...(includeOnBehalfOf ? { include_on_behalf_of: 'true' } : {}),
		start_time: timeRangeFilters.startTime.toISOString(),
		end_time: timeRangeFilters.endTime.toISOString(),
		limit: pageLimit,
		offset: pageOffset,
		query
	});

	const filterPaginationKey = $derived(
		JSON.stringify({
			...pillsSearchParamFilters,
			query,
			start_time: timeRangeFilters.startTime.toISOString(),
			end_time: timeRangeFilters.endTime.toISOString()
		})
	);

	function rememberAPIKeyFilterOptions(options: unknown[]) {
		for (const option of options) {
			if (typeof option !== 'string' && isAuditLogAPIKeyFilterOption(option)) {
				apiKeyFilterOptions[option.value] = option;
			}
		}
	}

	$effect(() => {
		const controller = new AbortController();
		if (!filters.api_key_id) {
			apiKeyFilterOptions = {};
			return;
		}
		AdminService.listLLMAuditLogFilterOptions('api_key_id', {
			...filters,
			offset: null,
			signal: controller.signal
		})
			.then((result) => {
				apiKeyFilterOptions = {};
				rememberAPIKeyFilterOptions(result.options ?? []);
			})
			.catch((error) => {
				if (!isAbortError(error) && !controller.signal.aborted) {
					console.error('Failed to fetch API key filter options:', error);
				}
			});
		return () => controller.abort();
	});

	$effect(() => {
		void filterPaginationKey;
		pageIndex = 0;
	});

	$effect(() => {
		const controller = new AbortController();
		const currentFilters = filters;

		loading = true;
		fetchError = null;

		AdminService.listLLMAuditLogs(currentFilters, { signal: controller.signal })
			.then((res) => {
				if (controller.signal.aborted) return;
				response = res;
				if (pageOffset > (res?.total ?? 0)) {
					pageIndex = 0;
				}
			})
			.catch((err) => {
				if (isAbortError(err) || controller.signal.aborted) return;
				console.error('Failed to fetch LLM audit logs:', err);
				fetchError =
					err instanceof Error ? err.message : m.audit_usage_audit_logs_model_load_logs_failed();
			})
			.finally(() => {
				if (controller.signal.aborted) return;
				loading = false;
			});

		return () => controller.abort();
	});

	afterNavigate(() => {
		UserService.listUsersIncludeDeleted().then((userData) => {
			users = userData;
		});
	});

	const handleQueryChange = (value: string) => {
		const url = new URL(page.url.toString());
		if (value) {
			url.searchParams.set('query', value);
		} else {
			url.searchParams.delete('query');
		}
		replaceState(url, {});
	};

	function handleDateChange({ start, end }: DateRange) {
		const url = new URL(page.url.toString());
		if (start) {
			url.searchParams.set('start_time', start.toISOString());
			url.searchParams.set('end_time', (end ?? endOfDay(start)).toISOString());
		}
		goto(url, { noScroll: true });
	}

	function nextPage() {
		if (!isReachedMax) pageIndex += 1;
	}

	function prevPage() {
		if (!isReachedMin) pageIndex -= 1;
	}

	function getFilterDisplayLabel(key: string) {
		const _key = key as keyof LLMAuditLogURLFilters;
		if (_key === 'outcome') return m.audit_usage_audit_logs_outcome();
		if (_key === 'api_key_id') return m.audit_usage_audit_logs_filter_api_key();
		if (_key === 'request_path') return m.audit_usage_audit_logs_model_filter_path();
		if (_key === 'served_provider') return m.audit_usage_audit_logs_model_filter_served_provider();
		if (_key === 'response_status') return m.core_status();
		if (_key === 'user_id') return m.core_col_user();
		if (_key === 'on_behalf_of') return m.identity_access_on_behalf_of();
		if (_key === 'actor_kind') return m.audit_usage_actor_kind();
		if (_key === 'user_agent') return m.audit_usage_audit_logs_user_agent();
		if (_key === 'client_session_id')
			return m.audit_usage_audit_logs_model_filter_client_session_id();
		if (_key === 'hide_models_requests')
			return m.audit_usage_audit_logs_model_filter_model_discovery();

		return key.replace(/_(\w)/g, ' $1');
	}

	function agentName(agentId: string, rowName?: string) {
		return agentDisplayName(agents.current, agentId, rowName);
	}

	// Names a user_id value: a user, or an agent as "agent:<id>", which is never looked up as a user.
	function userIdLabel(id: string, hasConflict?: () => boolean) {
		const agentId = parseAgentActor(id);
		if (agentId) return agentName(agentId);
		return withDisabledMarker(getUserDisplayName(usersMap, id, hasConflict), usersMap.get(id));
	}

	function getFilterValue(label: keyof LLMAuditLogURLFilters, value: string | number) {
		if (label === 'api_key_id') {
			const option = apiKeyFilterOptions[value.toString()];
			return option
				? getAuditLogAPIKeyFilterOptionLabel(
						option,
						(id) => getUserDisplayName(usersMap, id),
						agentName
					)
				: value.toString();
		}
		if (label === 'user_id' || label === 'on_behalf_of') return userIdLabel(value + '');
		if (label === 'actor_kind') return auditLogActorKindLabel(value + '');
		if (label === 'hide_models_requests')
			return value === 'true'
				? m.audit_usage_audit_logs_model_hidden()
				: m.audit_usage_audit_logs_model_shown();

		return value + '';
	}

	function handleRightSidebarClose() {
		rightSidebar?.hidePopover();
		selectedAuditLog = undefined;
		showFilters = false;
	}

	function buildExportURL(
		formType: 'export' | 'scheduled' | 'storage',
		next?: 'export' | 'scheduled'
	) {
		const url = new URL('/audit-logs/llm/exports', page.url.origin);
		page.url.searchParams.forEach((value, key) => {
			url.searchParams.set(key, value);
		});
		if (pillsSearchParamFilters.hide_models_requests === 'true') {
			url.searchParams.set('hide_models_requests', 'true');
		}
		// The export filters by user the way the list does: the choice only counts with a user filter.
		url.searchParams.delete('include_on_behalf_of');
		if (includeOnBehalfOf) {
			url.searchParams.set('include_on_behalf_of', 'true');
		}
		url.searchParams.set('form', formType);
		if (next) {
			url.searchParams.set('next', next);
		}
		return url;
	}

	export async function openExportForm(formType: 'export' | 'scheduled') {
		try {
			const response = await AdminService.getStorageCredentials();
			if (response.provider) {
				goto(buildExportURL(formType), { replaceState: false });
			} else {
				goto(buildExportURL('storage', formType), { replaceState: false });
			}
		} catch (error) {
			console.error('Failed to get storage credentials:', error);
			goto(buildExportURL('storage', formType), { replaceState: false });
		}
	}
</script>

<div class="flex flex-col gap-2 @container">
	<div class="flex flex-col gap-4 @min-[768px]:flex-row">
		<Search
			class="dark:bg-base-200 dark:border-base-400 bg-base-100 border border-transparent shadow-sm"
			onChange={handleQueryChange}
			placeholder={m.core_search_placeholder()}
			value={query}
		/>
		<div class="self-start @min-[768px]:self-end flex gap-4">
			{#if !hasDateRangeOverride}
				<AuditLogCalendar
					start={timeRangeFilters.startTime}
					end={timeRangeFilters.endTime}
					onChange={handleDateChange}
				/>
			{/if}
			<button
				class="btn btn-neutral h-12.5"
				onclick={() => {
					showFilters = true;
					selectedAuditLog = undefined;
					rightSidebar?.showPopover();
				}}
			>
				<Funnel class="size-4" />
				{m.core_filters_title()}
			</button>
		</div>
	</div>

	{#if hasUserFilter}
		<IncludeOnBehalfOfToggle />
	{/if}
	{#if hasFilterPills}
		<FilterPills
			{pillsSearchParamFilters}
			{getFilterDisplayLabel}
			{getFilterValue}
			isFilterClearable={(filterKey) => !propsFiltersKeys.has(String(filterKey))}
		/>
	{/if}
</div>

{#if loading}
	<AuditLogTableSkeleton />
{:else if fetchError}
	<div class="notification-error flex w-full items-center gap-3 p-4">
		<CircleAlert class="size-5 shrink-0" />
		<div class="flex flex-col gap-1">
			<p class="text-sm font-semibold">{m.audit_usage_audit_logs_model_unable_to_load_logs()}</p>
			<p class="text-sm font-light">{fetchError}</p>
		</div>
	</div>
{:else if displayTableData.length > 0}
	<LlmAuditLogsTable
		onSelectRow={(d: LLMAuditLog) => {
			showFilters = false;
			const agentId = auditLogAgentID(d);
			selectedAuditLog = {
				...d,
				user: agentId
					? auditLogAgentActorLabel(agentName(agentId, d.agentDisplayName))
					: getUserDisplayName(usersMap, d.userID),
				onBehalfOfName: agentId
					? auditLogOnBehalfOf(d.onBehalfOf, (id) => getUserDisplayName(usersMap, id))
					: undefined
			};
			rightSidebar?.showPopover();
		}}
		getUserDisplayName={(id: string) => getUserDisplayName(usersMap, id)}
		getAgentDisplayName={agentName}
	/>
{:else}
	<div class="flex flex-col items-center justify-center gap-4 px-6 py-16 text-center w-full">
		<Captions class="text-muted-content size-20 opacity-50" />
		<h4 class="text-muted-content text-lg font-semibold">
			{m.audit_usage_audit_logs_model_no_logs()}
		</h4>
		<p class="text-muted-content max-w-md text-sm font-light">
			{m.audit_usage_audit_logs_no_logs_hint()}
		</p>
	</div>
{/if}

<div class="flex grow"></div>

{#if !loading && total > 0 && numberOfPages > 1}
	<div class="sticky left-0 w-full bottom-0 bg-base-200 dark:bg-base-100 z-50 py-4">
		<div class="text-muted-content flex items-center justify-between gap-4 px-1 text-sm">
			<button
				class="hover:text-base-content flex gap-1 items-center disabled:opacity-50"
				disabled={isReachedMin}
				onclick={prevPage}
			>
				<ChevronLeft class="size-4" />
				{m.audit_usage_audit_logs_previous_page()}
			</button>
			<div class="flex gap-4">
				<div>
					{m.audit_usage_audit_logs_model_page_of({
						page: Intl.NumberFormat().format(pageIndex + 1),
						total: Intl.NumberFormat().format(numberOfPages || 1)
					})}
				</div>
			</div>
			<button
				class="hover:text-base-content flex gap-1 items-center disabled:opacity-50"
				disabled={isReachedMax}
				onclick={nextPage}
			>
				{m.audit_usage_audit_logs_next_page()}
				<ChevronRight class="size-4" />
			</button>
		</div>
	</div>
{/if}

<div
	bind:this={rightSidebar}
	popover
	class={twMerge(
		'drawer-legacy',
		selectedAuditLog ? 'md:max-w-[85vw] md:min-w-lg min-w-full max-w-full' : 'md:w-lg lg:w-xl'
	)}
	style={selectedAuditLog && !responsive.isMobile ? 'width: 32rem' : ''}
>
	{#if selectedAuditLog}
		{#if !responsive.isMobile && rightSidebar}
			<div
				role="none"
				class="absolute top-0 left-0 z-30 h-full w-3 cursor-col-resize"
				use:columnResize={{ column: rightSidebar, direction: 'right' }}
			></div>
		{/if}
	{/if}
	{#if selectedAuditLog}
		<LlmAuditLogDetails
			id={selectedAuditLog.id}
			auditLog={selectedAuditLog}
			onClose={handleRightSidebarClose}
		/>
	{:else if showFilters}
		<FiltersDrawer
			onClose={handleRightSidebarClose}
			filters={{ ...searchParamFilters, ...propsFilters }}
			getVisibleFilterKeys={() =>
				supportedFilters.filter((key) => !(isApiKeyScoped && key === 'api_key_id'))}
			isFilterDisabled={(filterId) => propsFiltersKeys.has(filterId)}
			isFilterClearable={(filterId) => !propsFiltersKeys.has(filterId)}
			isFilterMultiSelect={(filterId) => filterId !== 'hide_models_requests'}
			getDefaultValue={(filterId) => (filterId === 'hide_models_requests' ? 'true' : undefined)}
			getUserDisplayName={userIdLabel}
			getAgentDisplayName={agentName}
			{getFilterDisplayLabel}
			getFilterOptionLabel={(key, value) =>
				key === 'hide_models_requests'
					? value === 'true'
						? m.audit_usage_audit_logs_model_hidden()
						: m.audit_usage_audit_logs_model_shown()
					: key === 'actor_kind'
						? auditLogActorKindLabel(value)
						: value}
			endpoint={async (filterId, opts) => {
				const response = await AdminService.listLLMAuditLogFilterOptions(filterId, {
					...opts,
					...(includeOnBehalfOf ? { include_on_behalf_of: 'true' } : {}),
					query,
					start_time: timeRangeFilters.startTime.toISOString(),
					end_time: timeRangeFilters.endTime.toISOString()
				});
				if (filterId === 'api_key_id') rememberAPIKeyFilterOptions(response.options ?? []);
				return { options: response?.options ?? [] };
			}}
		/>
	{/if}
</div>
