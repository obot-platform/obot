<script lang="ts">
	import popover from '$lib/actions/popover.svelte';
	import { tooltip } from '$lib/actions/tooltip.svelte';
	import Calendar, { type DateRange } from '$lib/components/Calendar.svelte';
	import { m } from '$lib/i18n';
	import { responsive } from '$lib/stores';
	import { formatTimeRange, getTimeRangeShorthand } from '$lib/time';
	import type { Placement } from '@floating-ui/dom';
	import { set, startOfDay, subDays, subHours } from 'date-fns';
	import { twMerge } from 'tailwind-merge';

	type Props = {
		start: Date;
		end: Date;
		disabled?: boolean;
		disableCustomRange?: boolean;
		disableSubDayRanges?: boolean;
		onChange: (range: DateRange) => void;
		classes?: {
			input?: string;
			calendar?: string;
		};
		tooltipPlacement?: Placement;
		hideCustomRangeButton?: boolean;
	};

	let {
		start,
		end,
		disabled = false,
		disableCustomRange = false,
		disableSubDayRanges = false,
		onChange,
		classes,
		tooltipPlacement = 'top-end',
		hideCustomRangeButton = false
	}: Props = $props();

	let open = $state(false);
	const today = new Date();

	const actions = [
		{
			subDay: true,
			label: m.audit_usage_exports_calendar_last_hour(),
			onpointerdown: () => {
				end = set(new Date(), { milliseconds: 0, seconds: 59 });

				start = subHours(end, 1);

				onChange({ end: end, start });
				quickActionsPopover.toggle(false);
			}
		},
		{
			subDay: true,
			label: m.audit_usage_exports_calendar_last_6_hours(),
			onpointerdown: () => {
				end = set(new Date(), { milliseconds: 0, seconds: 59 });
				start = subHours(end, 6);

				onChange({ end, start });
				quickActionsPopover.toggle(false);
			}
		},
		{
			label: m.audit_usage_exports_calendar_last_24_hours(),
			onpointerdown: () => {
				end = set(new Date(), { milliseconds: 0, seconds: 59 });
				start = subHours(end, 24);

				onChange({ end, start });
				quickActionsPopover.toggle(false);
			}
		},
		{
			label: m.audit_usage_exports_calendar_last_n_days({ days: 7 }),
			onpointerdown: () => {
				end = set(new Date(), { milliseconds: 0, seconds: 59 });
				start = startOfDay(subDays(end, 7));

				onChange({ end, start: start });
				quickActionsPopover.toggle(false);
			}
		},
		{
			label: m.audit_usage_exports_calendar_last_n_days({ days: 30 }),
			onpointerdown: () => {
				end = set(new Date(), { milliseconds: 0, seconds: 59 });
				start = startOfDay(subDays(end, 30));

				onChange({ end, start: start });
				quickActionsPopover.toggle(false);
			}
		},
		{
			label: m.audit_usage_exports_calendar_last_n_days({ days: 60 }),
			onpointerdown: () => {
				end = set(new Date(), { milliseconds: 0, seconds: 59 });
				start = startOfDay(subDays(end, 60));

				onChange({ end, start: start });
				quickActionsPopover.toggle(false);
			}
		},
		{
			label: m.audit_usage_exports_calendar_last_n_days({ days: 90 }),
			onpointerdown: () => {
				end = set(new Date(), { milliseconds: 0, seconds: 59 });
				start = startOfDay(subDays(end, 90));

				onChange({ end, start: start });
				quickActionsPopover.toggle(false);
			}
		}
	];

	const visibleActions = $derived(
		actions.filter((action) => !disableSubDayRanges || !action.subDay)
	);

	const quickActionsPopover = popover({
		placement: 'bottom-start',
		offset: 4,
		onOpenChange: (val) => {
			open = val;
		}
	});

	const isSmallScreen = $derived(responsive.isMobile);

	function refAction(node: HTMLElement) {
		return quickActionsPopover.ref(node);
	}

	function tooltipAction(node: HTMLElement) {
		if (isSmallScreen) {
			return;
		}

		return quickActionsPopover.tooltip(node);
	}
</script>

<div class="flex w-full md:max-w-fit">
	<button
		type="button"
		class={twMerge(
			'dark:border-base-400 dark:hover:bg-base-300/70 dark:active:bg-base-300 dark:bg-base-100 hover:bg-base-100/70 active:bg-base-100 bg-base-100 relative z-40 flex min-h-12.5 flex-1 shrink-0 items-center gap-2 truncate rounded-l-sm border border-transparent px-4 text-sm shadow-sm transition-colors duration-200 disabled:opacity-50',
			!hideCustomRangeButton ? 'border-r-0' : 'rounded-r-sm',
			classes?.input
		)}
		{disabled}
		use:refAction
		onclick={() => {
			if (!disabled) {
				quickActionsPopover.toggle();
			}
		}}
		{@attach (node: HTMLElement) => {
			const response = tooltip(node, {
				text: m.audit_usage_exports_calendar_quick_actions(),
				placement: tooltipPlacement,
				classes: ['z-60']
			});

			return () => response.destroy();
		}}
	>
		<span class="bg-base-400 rounded-sm px-3 py-1 text-xs">
			{getTimeRangeShorthand(start, end)}
		</span>
		<span>
			{formatTimeRange(start, end)}
		</span>
	</button>

	<div
		class={twMerge(
			isSmallScreen
				? 'fixed inset-0 z-50 flex min-w-full items-center justify-center p-4 backdrop-blur-sm'
				: 'contents',
			!open && 'hidden'
		)}
		role="button"
		tabindex="-1"
		onclick={(ev) => {
			if (
				ev.target &&
				ev.currentTarget.contains(ev.target as HTMLElement) &&
				!(ev.currentTarget === ev.target)
			) {
				return;
			}
			quickActionsPopover.toggle(false);
		}}
		onkeydown={undefined}
	>
		{#key isSmallScreen}
			<div class="popover flex w-full max-w-sm flex-col py-2 md:max-w-fit" use:tooltipAction>
				<div class="mb-6 px-4 text-center text-lg font-medium md:hidden md:text-start">
					<div>{m.audit_usage_exports_calendar_select_export_range()}</div>
				</div>

				<div class="flex w-full min-w-36 flex-col">
					{#each visibleActions as action (action.label)}
						<button
							type="button"
							class="hover:bg-base-400/25 h-12 w-full min-w-max px-4 py-2 text-center last:border-b-transparent md:h-10 md:text-start"
							onclick={action.onpointerdown}
						>
							{action.label}
						</button>
					{/each}
				</div>
			</div>
		{/key}
	</div>

	{#if !hideCustomRangeButton}
		<Calendar
			compact
			class={twMerge(
				'dark:border-base-400 dark:bg-base-100 bg-base-100 relative z-40 flex min-h-12.5 shrink-0 items-center gap-2 truncate rounded-none rounded-r-sm border border-transparent px-4 text-sm shadow-sm',
				!disableCustomRange && 'hover:bg-base-100 dark:hover:bg-base-400',
				disableCustomRange && !disabled && 'disabled:opacity-100',
				classes?.calendar
			)}
			initialValue={{
				start: new Date(start),
				end: end ? new Date(end) : null
			}}
			{start}
			{end}
			disabled={disabled || disableCustomRange}
			{onChange}
			maxDate={today}
		/>
	{/if}
</div>
