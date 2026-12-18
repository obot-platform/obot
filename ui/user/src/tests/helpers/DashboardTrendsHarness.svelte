<script lang="ts">
	// Test-only: the Trends controls and Trends view as the Dashboard page composes them, so specs
	// can drive the date range and the customize dialog from the same markup the page uses.
	import type { DateRange } from '$lib/components/Calendar.svelte';
	import { getTimeRangeFilter } from '$lib/time';
	import DashboardTrendControls from '../../routes/dashboard/DashboardTrendControls.svelte';
	import DashboardTrends from '../../routes/dashboard/DashboardTrends.svelte';

	const initial = getTimeRangeFilter({ days: 30 });
	let start = $state(initial.startTime);
	let end = $state(initial.endTime);
	let busy = $state(false);
	let trends = $state<ReturnType<typeof DashboardTrends>>();

	function onRangeChange(range: DateRange) {
		if (!range.start || !range.end) return;
		start = range.start;
		end = range.end;
	}
</script>

<DashboardTrendControls
	{start}
	{end}
	{busy}
	{onRangeChange}
	onCustomize={() => trends?.openConfigure()}
/>
<DashboardTrends bind:this={trends} bind:start bind:end onBusyChange={(next) => (busy = next)} />
