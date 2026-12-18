<script lang="ts">
	import type { DateRange } from '$lib/components/Calendar.svelte';
	import AuditLogCalendar from '$lib/components/admin/audit-logs/AuditLogCalendar.svelte';
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import { m } from '$lib/i18n';
	import { Columns3Cog } from '@lucide/svelte';

	interface Props {
		start: Date;
		end: Date;
		busy?: boolean;
		onRangeChange: (range: DateRange) => void;
		onCustomize: () => void;
	}

	let { start, end, busy = false, onRangeChange, onCustomize }: Props = $props();
</script>

<AuditLogCalendar
	{start}
	{end}
	disabled={busy}
	disableCustomRange
	disableSubDayRanges
	onChange={onRangeChange}
	tooltipPlacement="bottom"
	hideCustomRangeButton
/>
<IconButton
	tooltip={{ text: m.dashboard_customize_trends(), placement: 'left' }}
	onclick={onCustomize}
	class="size-12.5 shadow-xs bg-base-100 dark:bg-base-100 border border-base-300 dark:border-base-400 hover:bg-base-200 dark:hover:bg-base-200"
>
	<Columns3Cog class="size-6" />
</IconButton>
