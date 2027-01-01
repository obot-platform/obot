<script lang="ts">
	import type { DateRange } from '$lib/components/Calendar.svelte';
	import Layout from '$lib/components/Layout.svelte';
	import { formatTokenUsageUSD } from '$lib/components/admin/token-usage/tokenUsageTimeline';
	import { PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { formatNumber } from '$lib/format';
	import { m } from '$lib/i18n';
	import {
		catalogEntry,
		PROVIDER_CATALOG,
		providerIcon,
		providerIconClass
	} from '$lib/services/llm-gateway/providers';
	import { profile, version } from '$lib/stores';
	import { getTimeRangeFilter } from '$lib/time';
	import { resolve } from '$lib/url';
	import DashboardTrendControls from './DashboardTrendControls.svelte';
	import DashboardTrends from './DashboardTrends.svelte';
	import HubCard from './HubCard.svelte';
	import HubRankList, { type HubRankItem } from './HubRankList.svelte';
	import Sparkline from './Sparkline.svelte';
	import { HubLoad, combinedStatus, type LoadStatus } from './hub.svelte';
	import {
		loadClaude,
		loadDevices,
		loadLLM,
		loadMCPInventory,
		loadMCPUsage,
		loadSkills,
		loadUsers
	} from './loaders';
	import {
		Activity,
		BrainCircuit,
		ChevronRight,
		Coins,
		Laptop,
		PencilRuler,
		Server,
		Settings2,
		SquareTerminal,
		UserCheck,
		Users,
		Wrench
	} from '@lucide/svelte';
	import { onMount, type Component, type ComponentProps, type Snippet } from 'svelte';
	import { fade } from 'svelte/transition';

	// The Dashboard is the hub: a headline band for the last 7 days, then either one card per area
	// of Obot or the Trends charts. Every card loads on its own; cards for areas the viewer can't
	// use stay hidden.

	const hasAdminAccess = !!profile.current.hasAdminAccess?.();
	const claudeSessionsEnabled =
		version.current.engine === 'kubernetes' && !!version.current.claudeEnvironmentsEnabled;
	const claudeAvailable = version.current.engine === 'docker' || claudeSessionsEnabled;

	const llm = new HubLoad(loadLLM, hasAdminAccess);
	const mcpUsage = new HubLoad(loadMCPUsage);
	const mcpInventory = new HubLoad(() => loadMCPInventory(hasAdminAccess));
	const skills = new HubLoad(() => loadSkills(hasAdminAccess));
	const claude = new HubLoad(
		() => loadClaude(hasAdminAccess, claudeSessionsEnabled),
		claudeAvailable
	);
	const devices = new HubLoad(loadDevices, hasAdminAccess);
	const users = new HubLoad(loadUsers, hasAdminAccess);

	onMount(() => {
		for (const l of [llm, mcpUsage, mcpInventory, skills, claude, devices, users]) {
			void l.load();
		}
	});

	type HubView = 'areas' | 'trends';

	let view = $state<HubView>('areas');
	let trendsVisited = $state(false);
	let trends = $state<ReturnType<typeof DashboardTrends>>();
	const initialTrendRange = getTimeRangeFilter({ days: 30 });
	let trendStart = $state(initialTrendRange.startTime);
	let trendEnd = $state(initialTrendRange.endTime);
	let trendBusy = $state(false);

	function selectView(next: HubView) {
		view = next;
		if (next === 'trends') trendsVisited = true;
	}

	function setTrendRange(range: DateRange) {
		if (!range.start || !range.end) return;
		trendStart = range.start;
		trendEnd = range.end;
	}

	const percent = (n: number, round: 'floor' | 'ceil' = 'floor') => {
		const tenths = Math.round(n * 10 * 1e6) / 1e6;
		return `${Math[round](tenths) / 10}%`;
	};

	interface Headline {
		id: string;
		label: string;
		status: LoadStatus;
		value?: number;
		format?: (n: number) => string;
		hint?: string;
		hintTone?: 'error';
		icon: Component<{ class?: string }>;
		href: string;
	}

	const headlines = $derived<Headline[]>(
		[
			{
				id: 'spend',
				label: m.dashboard_hub_llm_spend(),
				status: llm.status,
				value: llm.data?.spend,
				format: formatTokenUsageUSD,
				hint: llm.data
					? llm.data.modelCount > 0
						? (llm.data.modelCount === 1
								? m.dashboard_hub_over_models_one
								: m.dashboard_hub_over_models_other)({ count: llm.data.modelCount })
						: m.dashboard_hub_no_model_usage()
					: undefined,
				icon: Coins,
				href: '/usage?view=llm'
			},
			{
				id: 'requests',
				label: m.dashboard_hub_llm_requests(),
				status: llm.status,
				value: llm.data?.requests,
				format: (n: number) => formatNumber(Math.round(n)),
				hint: llm.data
					? llm.data.successRate !== undefined
						? m.dashboard_hub_percent_succeeded({ percent: percent(llm.data.successRate * 100) })
						: m.dashboard_hub_no_requests()
					: undefined,
				hintTone:
					llm.data?.successRate !== undefined && llm.data.successRate < 0.95 ? 'error' : undefined,
				icon: Activity,
				href: '/usage?view=llm'
			},
			{
				id: 'active-users',
				label: m.dashboard_hub_active_users(),
				status: users.status,
				value: users.data?.active,
				hint: users.data
					? (users.data.users === 1
							? m.dashboard_hub_of_total_users_one
							: m.dashboard_hub_of_total_users_other)({ count: users.data.users })
					: undefined,
				icon: UserCheck,
				href: '/identity-access?view=users'
			},
			{
				id: 'tool-calls',
				label: m.dashboard_hub_mcp_tool_calls(),
				status: mcpUsage.status,
				value: mcpUsage.data?.toolCalls,
				format: (n: number) => formatNumber(Math.round(n)),
				hint: mcpUsage.data
					? (mcpUsage.data.uniqueUsers === 1
							? m.dashboard_hub_by_users_one
							: m.dashboard_hub_by_users_other)({ count: mcpUsage.data.uniqueUsers })
					: undefined,
				icon: Wrench,
				href: '/usage?view=mcp'
			}
		].filter((h) => h.status !== 'off' && h.status !== 'hidden') as Headline[]
	);

	function headlineCellClass(index: number, count: number) {
		const wideColumns = count % 3 === 0 ? 3 : 4;
		const showLeftAtTwo = index % 2 === 1;
		const showLeftAtWide = index % wideColumns !== 0;
		const top =
			'before:pointer-events-none before:absolute before:top-0 before:left-1/2 before:block before:h-px before:w-[calc(100%-2rem)] before:-translate-x-1/2 before:bg-base-300 dark:before:bg-base-400';
		const left =
			'after:pointer-events-none after:absolute after:top-1/2 after:left-0 after:hidden after:h-[calc(100%-2rem)] after:w-px after:-translate-y-1/2 after:bg-base-300 dark:after:bg-base-400';
		return [
			'relative',
			index > 0 && top,
			index === 1 && '@sm:before:hidden',
			index > 0 && '@5xl:before:hidden',
			(showLeftAtTwo || showLeftAtWide) && left,
			showLeftAtTwo && '@sm:after:block',
			showLeftAtWide && '@5xl:after:block',
			showLeftAtTwo && !showLeftAtWide && '@5xl:after:hidden'
		];
	}

	// Attention lines, worst first.

	const llmAttention = $derived(
		llm.data?.successRate !== undefined && llm.data.successRate < 0.95
			? {
					text: m.dashboard_hub_llm_failures({
						percent: percent((1 - llm.data.successRate) * 100, 'ceil')
					}),
					href: '/audit-logs?view=llm',
					tone: 'warning' as const
				}
			: undefined
	);

	const skillsAttention = $derived(
		skills.data?.invalid
			? {
					text: (skills.data.invalid === 1
						? m.dashboard_hub_skills_invalid_one
						: m.dashboard_hub_skills_invalid_other)({ count: skills.data.invalid }),
					href: '/skills',
					tone: 'warning' as const
				}
			: undefined
	);

	const claudeAttention = $derived(
		claude.data?.blockedEgress
			? {
					text: (claude.data.blockedEgress === 1
						? m.dashboard_hub_egress_blocked_one
						: m.dashboard_hub_egress_blocked_other)({ count: claude.data.blockedEgress }),
					href: '/audit-logs?view=egress&outcome=denied',
					tone: 'warning' as const
				}
			: undefined
	);

	const platformAttention = $derived.by(() => {
		const v = version.current;
		if ((v.licenseEntitlementViolations?.length ?? 0) > 0) {
			return {
				text: m.dashboard_hub_license_issue(),
				href: '/admin/platform?view=license',
				tone: 'error' as const
			};
		}
		if (v.upgradeAvailable && v.latestVersion) {
			return {
				text: m.dashboard_hub_upgrade_available({ version: v.latestVersion }),
				href: '/admin/platform',
				tone: 'warning' as const
			};
		}
		return undefined;
	});

	type HubCardProps = Omit<ComponentProps<typeof HubCard>, 'children' | 'class'>;

	interface HubCardConfig {
		props: HubCardProps;
		extra?: Snippet;
	}

	const cards = $derived<HubCardConfig[]>([
		{
			props: {
				id: 'llm',
				title: m.nav_llm_gateway(),
				description: m.dashboard_hub_llm_description(),
				badge: m.dashboard_hub_badge_last_7_days(),
				icon: BrainCircuit,
				href: '/models',
				status: llm.status,
				attention: llmAttention,
				stats: llm.data
					? [
							{
								label: m.dashboard_hub_spend(),
								value: llm.data.spend,
								format: formatTokenUsageUSD
							},
							{
								label: m.dashboard_hub_requests(),
								value: llm.data.requests,
								format: (n) => formatNumber(Math.round(n))
							},
							{
								label: m.dashboard_hub_success_rate(),
								value: llm.data.successRate === undefined ? undefined : llm.data.successRate * 100,
								format: (n) => percent(n)
							}
						]
					: [],
				links: [
					{ label: m.nav_llm_gateway(), href: '/models' },
					{ label: m.nav_usage(), href: '/usage?view=llm' },
					{ label: m.nav_audit_logs(), href: '/audit-logs?view=llm' }
				]
			},
			extra: llmExtra
		},
		{
			props: {
				id: 'mcp',
				title: m.dashboard_hub_mcp_title(),
				description: m.dashboard_hub_mcp_description(),
				badge: m.dashboard_hub_badge_last_7_days(),
				icon: Server,
				href: '/mcp-servers',
				status: combinedStatus(mcpInventory, mcpUsage),
				stats: [
					{ label: m.nav_vmcps(), value: mcpInventory.data?.vmcps },
					{ label: m.dashboard_hub_catalog_entries(), value: mcpInventory.data?.catalogEntries },
					{
						label: m.dashboard_hub_tool_calls(),
						value: mcpUsage.data?.toolCalls,
						format: (n) => formatNumber(Math.round(n))
					}
				],
				links: [
					{ label: m.nav_vmcps(), href: '/vmcps' },
					{ label: m.nav_mcp_servers(), href: '/mcp-servers' },
					{ label: m.nav_usage(), href: '/usage?view=mcp' },
					{ label: m.nav_audit_logs(), href: '/audit-logs' }
				]
			},
			extra: mcpExtra
		},
		{
			props: {
				id: 'devices',
				title: m.nav_inventory(),
				description: m.dashboard_hub_devices_description(),
				badge: m.dashboard_hub_badge_last_30_days(),
				icon: Laptop,
				href: '/inventory?view=overview',
				status: devices.status,
				stats: devices.data
					? [
							{ label: m.dashboard_hub_scanned_devices(), value: devices.data.devices },
							{ label: m.dashboard_unique_clients(), value: devices.data.clients },
							{ label: m.dashboard_unique_mcps(), value: devices.data.mcpServers }
						]
					: [],
				links: [
					{ label: m.dashboard_unique_devices(), href: '/inventory?view=devices' },
					{ label: m.dashboard_device_clients(), href: '/inventory?view=device-clients' },
					{ label: m.dashboard_unique_mcps(), href: '/inventory?view=device-mcp-servers' },
					{ label: m.dashboard_unique_skills(), href: '/inventory?view=device-skills' }
				]
			},
			extra: devicesExtra
		},
		...(claudeAvailable
			? [
					{
						props: {
							id: 'claude',
							title: m.nav_claude_environments(),
							description: m.dashboard_hub_claude_description(),
							icon: SquareTerminal,
							href: '/claude-environments',
							status: claude.status,
							attention: claudeAttention,
							stats: claude.data
								? [
										{ label: m.dashboard_hub_environments(), value: claude.data.environments },
										...(claudeSessionsEnabled
											? [
													{ label: m.dashboard_hub_running_sessions(), value: claude.data.running },
													hasAdminAccess
														? {
																label: m.dashboard_hub_blocked_egress(),
																value: claude.data.blockedEgress,
																tone: 'warning' as const
															}
														: { label: m.dashboard_hub_sessions(), value: claude.data.sessions }
												]
											: [])
									]
								: [],
							links: [
								{ label: m.nav_claude_environments(), href: '/claude-environments' },
								...(claudeSessionsEnabled
									? [
											{
												label: m.dashboard_hub_sessions(),
												href: '/claude-environments?view=sessions'
											},
											...(hasAdminAccess
												? [
														{
															label: m.dashboard_hub_egress_logs(),
															href: '/audit-logs?view=egress'
														}
													]
												: [])
										]
									: [])
							]
						}
					} satisfies HubCardConfig
				]
			: []),
		{
			props: {
				id: 'skills',
				title: m.nav_skills(),
				description: m.dashboard_hub_skills_description(),
				icon: PencilRuler,
				href: '/skills',
				status: skills.status,
				attention: skillsAttention,
				stats: skills.data
					? [
							{ label: m.dashboard_hub_skills(), value: skills.data.skills },
							{ label: m.dashboard_hub_skill_sources(), value: skills.data.sources }
						]
					: [],
				links: [{ label: m.nav_skills(), href: '/skills' }]
			}
		},
		{
			props: {
				id: 'identity',
				title: m.nav_identity_access(),
				description: m.dashboard_hub_identity_description(),
				icon: Users,
				href: '/identity-access',
				status: users.status,
				stats: users.data
					? [
							{ label: m.dashboard_hub_users(), value: users.data.users },
							{ label: m.dashboard_hub_active_users(), value: users.data.active },
							{ label: m.dashboard_hub_new_users(), value: users.data.newUsers }
						]
					: [],
				links: [
					{ label: m.dashboard_hub_users(), href: '/identity-access?view=users' },
					{ label: m.dashboard_api_keys(), href: '/identity-access?view=api-keys' },
					{ label: m.dashboard_hub_agents(), href: '/identity-access?view=agent-identities' }
				]
			}
		},
		{
			props: {
				id: 'platform',
				title: m.nav_platform(),
				description: m.dashboard_hub_platform_description(),
				icon: Settings2,
				href: '/admin/platform',
				status: hasAdminAccess ? 'ready' : 'off',
				attention: platformAttention,
				stats: [
					{
						label: m.dashboard_hub_version(),
						value: version.current.obot || undefined,
						valueClass: 'text-xs font-medium text-center'
					},
					{
						label: m.dashboard_hub_engine(),
						value: version.current.engine || undefined,
						valueClass: 'text-xs font-medium text-center capitalize'
					},
					...(version.current.userLimit
						? [
								{
									label: m.dashboard_hub_licensed_users(),
									value: version.current.userCount ?? 0,
									suffix: `/ ${version.current.userLimit}`
								}
							]
						: [])
				],
				links: [
					{ label: m.dashboard_hub_license(), href: '/admin/platform?view=license' },
					{ label: m.dashboard_hub_settings(), href: '/admin/platform?view=settings' }
				]
			}
		}
	]);

	function mcpIconUrl(server: { mcpID: string; name?: string; serverName?: string }) {
		const icons = mcpInventory.data?.icons ?? [];
		const byId = icons.find((icon) => icon.id === server.mcpID);
		if (byId) return byId.icon;
		const names = [server.name, server.serverName].flatMap((name) =>
			name ? [name.trim().toLowerCase()] : []
		);
		return icons.find((icon) =>
			icon.name ? names.includes(icon.name.trim().toLowerCase()) : false
		)?.icon;
	}

	function providerCatalogId(model: string, provider?: string) {
		if (provider && catalogEntry(provider)) return provider;
		const head = model.split('/')[0]?.trim().toLowerCase();
		if (head && catalogEntry(head)) return head;
		const haystack = model.toLowerCase();
		return [...PROVIDER_CATALOG]
			.sort((a, b) => b.id.length - a.id.length)
			.find((item) => {
				const id = item.id.replace(/[.*+?^${}()|[\]\\]/g, (char) => `\\${char}`);
				return new RegExp(`(?:^|[^a-z0-9])${id}(?:[^a-z0-9]|$)`).test(haystack);
			})?.id;
	}

	const mcpServerRows = $derived.by((): HubRankItem[] => {
		const data = mcpUsage.data;
		if (!data || data.toolCalls <= 0) return [];
		return data.topServers.map((server) => ({
			key: `${server.mcpID}:${server.name}`,
			name: server.name,
			valueLabel: formatNumber(server.count),
			percentLabel: percent((server.count / data.toolCalls) * 100),
			share: (server.count / data.toolCalls) * 100,
			iconUrl: mcpIconUrl(server),
			icon: 'server'
		}));
	});

	const deviceRows = $derived.by((): HubRankItem[] => {
		const data = devices.data;
		if (!data || data.devices <= 0) return [];
		const badge = {
			client: m.dashboard_hub_kind_client(),
			mcp: m.dashboard_hub_kind_mcp_server()
		};
		return data.highlights.map((item) => ({
			key: `${item.kind}:${item.name}`,
			name: item.name,
			valueLabel: (item.devices === 1
				? m.dashboard_hub_on_devices_one
				: m.dashboard_hub_on_devices_other)({ count: item.devices }),
			percentLabel: percent((item.devices / data.devices) * 100),
			share: (item.devices / data.devices) * 100,
			badge: badge[item.kind]
		}));
	});

	const topModelRow = $derived.by((): HubRankItem | undefined => {
		const data = llm.data;
		const top = data?.topModel;
		if (!data || !top || data.spend <= 0) return undefined;
		const providerId = providerCatalogId(top.model, top.provider);
		const iconUrl = providerId ? providerIcon(providerId) : undefined;
		const head = top.model.split('/')[0]?.trim() || top.model;
		return {
			key: top.model,
			name: top.model,
			valueLabel: formatTokenUsageUSD(top.spend),
			percentLabel: percent((top.spend / data.spend) * 100),
			share: (top.spend / data.spend) * 100,
			iconUrl,
			iconClass: providerId ? providerIconClass(providerId) : undefined,
			letter: iconUrl ? undefined : head.charAt(0).toUpperCase()
		};
	});
</script>

<svelte:head>
	<title>{m.dashboard_page_title()}</title>
</svelte:head>

<Layout title={m.nav_dashboard()} classes={{ childrenContainer: 'max-w-none', container: '' }}>
	<div class="@container flex min-w-0 w-full flex-col gap-3">
		<!-- Headline band: the last 7 days at a glance -->
		<section class="paper gap-0 p-0" aria-labelledby="hub-headline-title">
			<div
				class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300 dark:border-base-400 px-4 py-2"
			>
				<div>
					<h2 id="hub-headline-title" class="text-xs font-semibold tracking-wider uppercase">
						{m.dashboard_hub_headline_title()}
					</h2>
				</div>
			</div>
			<div
				class={[
					'grid grid-cols-1 overflow-hidden rounded-lg',
					'@sm:grid-cols-2',
					headlines.length % 3 === 0 ? '@5xl:grid-cols-3' : '@5xl:grid-cols-4'
				]}
			>
				{#each headlines as h, i (h.id)}
					{@const Icon = h.icon}
					<a
						href={resolve(h.href)}
						class={[
							'group flex items-center justify-between gap-3 p-4 transition-colors hover:bg-base-200 dark:hover:bg-base-300',
							headlineCellClass(i, headlines.length)
						]}
						aria-label={h.label}
					>
						<span class="flex flex-col gap-1 max-w-[calc(100%-2rem)]">
							<span class="text-xs font-medium text-base-content/75">{h.label}</span>
							{#if h.status === 'loading'}
								<span
									class="skeleton h-7 w-20 rounded"
									role="status"
									aria-label={m.dashboard_hub_loading()}
								></span>
							{:else if h.status === 'error' || h.value === undefined}
								<span class="text-xl font-semibold text-muted-content">—</span>
							{:else}
								<span class="text-xl font-semibold tabular-nums tracking-tight">
									{#if h.format}
										{h.format(h.value)}
									{:else}
										{h.value.toLocaleString()}
									{/if}
								</span>
							{/if}
							{#if h.hint}
								<span
									class={[
										'text-xs truncate line-clamp-1',
										h.hintTone === 'error' ? 'text-error font-medium' : 'text-base-content/75'
									]}
								>
									{h.hint}
								</span>
							{/if}
						</span>
						<span class="relative grid size-6 shrink-0 place-items-center">
							<Icon
								class="col-start-1 row-start-1 size-6 text-primary transition-opacity duration-200 group-hover:opacity-0"
							/>
							<ChevronRight
								class="col-start-1 row-start-1 size-5 text-muted-content opacity-0 transition-all duration-200 group-hover:translate-x-0.5 group-hover:opacity-100"
							/>
						</span>
					</a>
				{/each}
			</div>
		</section>

		<!-- Areas and Trends share this spot; the boxed tabs choose which one is showing. -->
		<div class="flex flex-col gap-3">
			<div class="flex flex-col @md:flex-row w-full flex-wrap items-center justify-between gap-3">
				<div
					class="tabs tabs-box bg-base-300 shadow-inner w-full @md:w-fit flex items-center flex-nowrap font-semibold h-12.5"
					role="tablist"
					aria-label={m.dashboard_hub_views_label()}
				>
					<button
						type="button"
						id="hub-tab-areas"
						class="tab flex-1 md:w-36 md:flex-none"
						role="tab"
						aria-selected={view === 'areas'}
						onclick={() => selectView('areas')}
					>
						{m.dashboard_hub_areas_title()}
					</button>
					<button
						type="button"
						id="hub-tab-trends"
						class="tab flex-1 md:w-36 md:flex-none"
						role="tab"
						aria-selected={view === 'trends'}
						onclick={() => selectView('trends')}
					>
						{m.dashboard_hub_trends_title()}
					</button>
				</div>
				{#if view === 'trends'}
					<div class="flex items-center gap-2" in:fade={{ duration: PAGE_TRANSITION_DURATION }}>
						<DashboardTrendControls
							start={trendStart}
							end={trendEnd}
							busy={trendBusy}
							onRangeChange={setTrendRange}
							onCustomize={() => trends?.openConfigure()}
						/>
					</div>
				{/if}
			</div>
			<div class="grid">
				<div
					id="hub-panel-areas"
					role="tabpanel"
					aria-labelledby="hub-tab-areas"
					class={['col-start-1 row-start-1', view !== 'areas' && 'pointer-events-none']}
					hidden={view === 'areas' ? undefined : 'until-found'}
					onbeforematch={() => selectView('areas')}
				>
					<div class="grid grid-cols-1 gap-4 @2xl:grid-cols-2 @5xl:grid-cols-3">
						{#each cards as card (card.props.id)}
							<HubCard {...card.props}>
								{@render card.extra?.()}
							</HubCard>
						{/each}
					</div>
				</div>
				<div
					id="hub-panel-trends"
					role="tabpanel"
					aria-labelledby="hub-tab-trends"
					class={['col-start-1 row-start-1', view !== 'trends' && 'pointer-events-none']}
					hidden={view === 'trends' ? undefined : 'until-found'}
					onbeforematch={() => selectView('trends')}
				>
					{#if trendsVisited}
						<DashboardTrends
							bind:this={trends}
							start={trendStart}
							end={trendEnd}
							onBusyChange={(busy) => (trendBusy = busy)}
						/>
					{/if}
				</div>
			</div>
		</div>
	</div>
</Layout>

{#snippet llmExtra()}
	{#if llm.data}
		<Sparkline values={llm.data.buckets} label={m.dashboard_hub_requests_over_time()} />
		{#if topModelRow}
			<HubRankList
				title={m.dashboard_hub_top_model_label()}
				caption={m.dashboard_hub_of_spend({ spend: formatTokenUsageUSD(llm.data.spend) })}
				items={[topModelRow]}
			/>
		{/if}
	{/if}
{/snippet}

{#snippet mcpExtra()}
	{#if mcpServerRows.length > 0 && mcpUsage.data}
		<HubRankList
			title={m.dashboard_hub_most_used_servers()}
			caption={(mcpUsage.data.toolCalls === 1
				? m.dashboard_hub_of_tool_calls_one
				: m.dashboard_hub_of_tool_calls_other)({
				count: formatNumber(mcpUsage.data.toolCalls)
			})}
			items={mcpServerRows}
		/>
	{/if}
{/snippet}

{#snippet devicesExtra()}
	{#if deviceRows.length > 0 && devices.data}
		<HubRankList
			title={m.dashboard_hub_most_common()}
			caption={(devices.data.devices === 1
				? m.dashboard_hub_across_devices_one
				: m.dashboard_hub_across_devices_other)({ count: devices.data.devices })}
			items={deviceRows}
			icons={false}
		/>
	{/if}
{/snippet}
