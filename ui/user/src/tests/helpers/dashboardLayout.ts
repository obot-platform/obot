import {
	DEVICE_STAT_IDS,
	MODEL_STAT_IDS,
	defaultHideWhenEmpty,
	type DashboardConfig,
	type DashboardRow,
	type WidgetId
} from '$lib/services/dashboard/layout';

function widgets(ids: WidgetId[]): DashboardRow {
	return {
		kind: 'widgets',
		items: ids.map((id) => ({ id, hideWhenEmpty: defaultHideWhenEmpty(id) }))
	};
}

export function sectionedLayout(): DashboardConfig {
	return {
		rows: [
			{
				kind: 'box',
				id: 'box-mcp-servers',
				rows: [
					{ kind: 'header', id: 'header-mcp-servers', text: 'MCP Servers', visibility: 'always' },
					widgets(['top-servers-used']),
					widgets(['popular-tools', 'tool-response-time']),
					widgets(['token-usage'])
				]
			},
			{
				kind: 'box',
				id: 'box-inventory',
				rows: [
					{ kind: 'header', id: 'header-inventory', text: 'Inventory', visibility: 'device-scans' },
					widgets(['device-scan-stats']),
					widgets(['device-clients', 'top-device-mcps', 'top-device-skills']),
					widgets(['device-scan-timeline'])
				]
			}
		],
		deviceStats: [...DEVICE_STAT_IDS],
		modelStats: [...MODEL_STAT_IDS]
	};
}
