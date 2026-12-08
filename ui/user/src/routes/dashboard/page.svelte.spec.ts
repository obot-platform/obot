import { Group } from '$lib/services';
import { createMockProfile, preparePageData } from '../../tests/helpers/pageData';
import {
	getTokenUsageStatsResponse,
	getVersionResponse,
	listUsersResponse
} from '../../tests/mocks/data';
import { worker } from '../../tests/mocks/worker';
import DashboardPage from './+page.svelte';
import { http, HttpResponse } from 'msw';
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const now = new Date().toISOString();

function mockHubApis(overrides: Parameters<typeof worker.use> = []) {
	worker.use(
		...overrides,
		http.get('*/api/token-usage-stats', () =>
			HttpResponse.json({
				...getTokenUsageStatsResponse,
				totals: {
					requests: 1200,
					successes: 1080,
					fallbacks: 0,
					avgDurationMs: 900,
					inputTokens: 1,
					outputTokens: 1,
					totalTokens: 2,
					totalSpend: 42.5
				},
				topModelsBySpend: [
					{
						model: 'claude-sonnet',
						provider: 'anthropic',
						requests: 800,
						successes: 800,
						fallbacks: 0,
						avgDurationMs: 900,
						inputTokens: 1,
						outputTokens: 1,
						totalTokens: 2,
						totalSpend: 30
					},
					{
						model: 'gpt-5',
						provider: 'openai',
						requests: 400,
						successes: 280,
						fallbacks: 0,
						avgDurationMs: 900,
						inputTokens: 1,
						outputTokens: 1,
						totalTokens: 2,
						totalSpend: 12.5
					}
				]
			})
		),
		http.get('*/api/token-usage', () => HttpResponse.json({ items: [] })),
		http.get('*/api/mcp-stats', () =>
			HttpResponse.json({
				// totalCalls and uniqueUsers count every MCP request, internal servers included. The
				// hub counts only external tools/call rows: 321 calls by 4 users.
				items: [
					{
						mcpID: 'ms1external',
						mcpServerInstanceName: '',
						mcpServerName: 'search',
						mcpServerDisplayName: 'Search',
						toolCalls: [
							{
								toolName: 'query',
								callCount: 300,
								items: ['u1', 'u2', 'u3'].map((userID) => toolCallItem(userID))
							},
							{
								toolName: 'fetch',
								callCount: 21,
								items: ['u3', 'u4', ''].map((userID) => toolCallItem(userID))
							}
						],
						resourceReads: [{ resourceUri: 'file://a', readCount: 7 }]
					},
					{
						mcpID: 'sms1internal',
						mcpServerInstanceName: '',
						mcpServerName: 'obot',
						mcpServerDisplayName: 'Obot Internal',
						toolCalls: [{ toolName: 'ping', callCount: 50, items: [toolCallItem('u9')] }]
					}
				],
				timeStart: now,
				timeEnd: now,
				totalCalls: 999,
				uniqueUsers: 9
			})
		),
		http.get('*/api/skills', () =>
			HttpResponse.json({
				items: [
					{ id: 's1', type: 'skill' },
					{ id: 's2', type: 'skill', valid: false, validationError: 'missing SKILL.md' }
				]
			})
		),
		http.get('*/api/devices/scan-stats', () =>
			HttpResponse.json({
				timeStart: now,
				timeEnd: now,
				deviceCount: 17,
				userCount: 9,
				clients: [{ name: 'Claude Code', deviceCount: 12 }],
				mcpServers: [],
				skills: [],
				scanTimestamps: []
			})
		)
	);
}

function toolCallItem(userID: string) {
	return {
		createdAt: now,
		userID,
		processingTimeMs: 10,
		responseStatus: 200,
		error: ''
	};
}

async function renderDashboard(groups: string[], engine: 'docker' | 'kubernetes' = 'docker') {
	const data = await preparePageData({
		profile: createMockProfile(groups),
		version: { ...getVersionResponse, engine, claudeEnvironmentsEnabled: true }
	});
	return render(DashboardPage, { data } as never);
}

const card = (id: string) => page.getByTestId(`hub-card-${id}`);

describe('Dashboard hub', () => {
	it('leads with the last 7 days', async () => {
		mockHubApis();
		await renderDashboard([Group.ADMIN]);

		await expect
			.element(page.getByRole('link', { name: 'LLM spend' }).getByText('$42.50'))
			.toBeVisible();
		await expect
			.element(page.getByRole('link', { name: 'MCP tool calls' }).getByText('321'))
			.toBeVisible();
	});

	it('adds a short hint under each headline with a number', async () => {
		mockHubApis();
		await renderDashboard([Group.ADMIN]);

		await expect
			.element(page.getByRole('link', { name: 'LLM spend' }).getByText('over 2 models'))
			.toBeVisible();
		await expect
			.element(page.getByRole('link', { name: 'LLM requests' }).getByText('90% succeeded'))
			.toBeVisible();
		await expect
			.element(page.getByRole('link', { name: 'MCP tool calls' }).getByText('by 4 users'))
			.toBeVisible();
		await expect
			.element(page.getByRole('link', { name: 'Active users' }).getByText('of 1 total user'))
			.toBeVisible();
	});

	it('says when there is no LLM usage yet', async () => {
		mockHubApis([
			http.get('*/api/token-usage-stats', () =>
				HttpResponse.json({
					...getTokenUsageStatsResponse,
					totals: {
						requests: 0,
						successes: 0,
						fallbacks: 0,
						avgDurationMs: 0,
						inputTokens: 0,
						outputTokens: 0,
						totalTokens: 0,
						totalSpend: 0
					},
					topModelsBySpend: [],
					topModelsByRequests: []
				})
			)
		]);
		await renderDashboard([Group.ADMIN]);

		await expect
			.element(
				page.getByRole('link', { name: 'LLM spend' }).getByText('No model usage in the last 7 days')
			)
			.toBeVisible();
		await expect
			.element(
				page.getByRole('link', { name: 'LLM requests' }).getByText('No requests in the last 7 days')
			)
			.toBeVisible();
	});

	it('flags what needs attention in each area', async () => {
		mockHubApis();
		await renderDashboard([Group.ADMIN]);

		await expect
			.element(
				card('llm').getByRole('link', { name: '10% of LLM requests failed in the last 7 days' })
			)
			.toHaveAttribute('href', '/audit-logs?view=llm');
		await expect
			.element(card('skills').getByRole('link', { name: '1 skill failed validation' }))
			.toHaveAttribute('href', '/skills');
	});

	it('shows every area to admins, with links into each', async () => {
		mockHubApis();
		await renderDashboard([Group.ADMIN]);

		await expect.element(card('llm').getByText('Top model')).toBeVisible();
		await expect.element(card('llm').getByText('claude-sonnet')).toBeVisible();
		await expect
			.element(card('llm').getByCSS('img[src="/admin/assets/anthropic_icon.svg"]'))
			.toBeVisible();
		await expect.element(card('llm').getByText('$30.00')).toBeVisible();
		await expect.element(card('devices').getByText('Claude Code')).toBeVisible();
		await expect.element(card('devices').getByText('12 devices')).toBeVisible();
		await expect.element(card('devices').getByText('Client', { exact: true })).toBeVisible();
		await expect.element(card('mcp').getByText('Most used MCP servers')).toBeVisible();
		await expect.element(card('mcp').getByText('Search')).toBeVisible();
		await expect.element(card('mcp').getByText('of 321 tool calls')).toBeVisible();
		for (const id of ['mcp', 'skills', 'identity', 'platform']) {
			await expect.element(card(id)).toBeVisible();
		}
		await expect
			.element(card('mcp').getByRole('link', { name: 'vMCPs' }))
			.toHaveAttribute('href', '/vmcps');
	});

	it('hides admin-only areas from power users', async () => {
		mockHubApis();
		await renderDashboard([Group.POWERUSER]);

		await expect.element(card('mcp')).toBeVisible();
		for (const id of ['llm', 'devices', 'identity', 'platform']) {
			await expect.element(card(id)).not.toBeInTheDocument();
		}
		await expect.element(page.getByRole('link', { name: 'LLM spend' })).not.toBeInTheDocument();
		await expect.element(page.getByRole('link', { name: 'Active users' })).not.toBeInTheDocument();
		await expect.element(page.getByRole('link', { name: 'MCP tool calls' })).toBeVisible();
	});

	it('keeps a failing card with its links and hides one the viewer may not use', async () => {
		mockHubApis([
			http.get('*/api/devices/scan-stats', () => new HttpResponse('boom', { status: 500 })),
			http.get('*/api/skills', () => new HttpResponse('forbidden', { status: 403 }))
		]);
		await renderDashboard([Group.ADMIN]);

		await expect
			.element(card('devices').getByText(/Numbers aren't available right now/))
			.toBeVisible();
		await expect
			.element(card('devices').getByRole('link', { name: 'Unique Devices' }))
			.toHaveAttribute('href', '/inventory?view=devices');
		await expect.element(card('identity')).toBeVisible();
		await expect.element(card('skills')).not.toBeInTheDocument();
	});

	it('links Claude sessions and egress logs only where those views exist', async () => {
		mockHubApis([
			http.get('*/api/claude-environments', () => HttpResponse.json({ environments: [{}, {}] })),
			http.get('*/api/claude-sessions', () => HttpResponse.json({ items: [] })),
			http.get('*/api/egress-audit-logs', () => HttpResponse.json({ items: [], total: 3 }))
		]);
		const { unmount } = await renderDashboard([Group.ADMIN], 'kubernetes');

		await expect
			.element(card('claude').getByRole('link', { name: 'Sessions' }))
			.toHaveAttribute('href', '/claude-environments?view=sessions');
		await expect
			.element(card('claude').getByRole('link', { name: 'Egress logs' }))
			.toHaveAttribute('href', '/audit-logs?view=egress');
		unmount();

		await renderDashboard([Group.ADMIN], 'docker');

		await expect.element(card('claude').getByText('Environments').first()).toBeVisible();
		for (const name of ['Sessions', 'Egress logs']) {
			await expect.element(card('claude').getByRole('link', { name })).not.toBeInTheDocument();
		}
		await expect.element(card('claude').getByText('Blocked egress')).not.toBeInTheDocument();
		await expect.element(card('claude').getByText('Running sessions')).not.toBeInTheDocument();
	});

	it('toggles between the areas and trends views', async () => {
		mockHubApis();
		await renderDashboard([Group.ADMIN]);

		const areas = page.getByRole('tab', { name: 'Areas' });
		const trends = page.getByRole('tab', { name: 'Trends' });

		await expect.element(areas).toHaveAttribute('aria-selected', 'true');
		await expect.element(card('mcp')).toBeVisible();
		await expect
			.element(page.getByRole('button', { name: /Last 30 Days/ }))
			.not.toBeInTheDocument();
		await expect
			.element(page.getByRole('tabpanel', { name: 'Trends' }))
			.toHaveAttribute('hidden', 'until-found');

		await trends.click();

		await expect.element(trends).toHaveAttribute('aria-selected', 'true');
		await expect.element(page.getByRole('region', { name: 'Trends' })).toBeVisible();
		await expect.element(page.getByRole('button', { name: /Last 30 Days/ })).toBeVisible();
		await expect.element(page.getByRole('button', { name: 'Customize Trends' })).toBeVisible();
		await expect.element(card('mcp')).not.toBeVisible();
		await expect
			.element(page.getByRole('tabpanel', { name: 'Areas' }))
			.toHaveAttribute('hidden', 'until-found');

		await areas.click();

		await expect.element(areas).toHaveAttribute('aria-selected', 'true');
		await expect.element(card('mcp')).toBeVisible();
		await expect
			.element(page.getByRole('button', { name: /Last 30 Days/ }))
			.not.toBeInTheDocument();
	});
});
