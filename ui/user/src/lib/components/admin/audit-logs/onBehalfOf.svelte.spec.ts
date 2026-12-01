import { page as appPage } from '$app/state';
import { Group, UserService, type OrgUser } from '$lib/services';
import { profile } from '$lib/stores';
import { createMockProfile } from '../../../../tests/helpers/pageData';
import { worker } from '../../../../tests/mocks/worker';
import AuditLogsPageContent from './AuditLogsPageContent.svelte';
import LlmAuditLogsContent from './LlmAuditLogsContent.svelte';
import { http, HttpResponse } from 'msw';
import type { Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

// The URL is reactive, and applying filters changes it, so a filter can be followed from the drawer to the request.
vi.mock('$app/state', async (importOriginal) => {
	const actual = await importOriginal<typeof import('$app/state')>();
	const { createAppState } = await import('../../../../tests/helpers/navigation.svelte');
	return createAppState(actual);
});

vi.mock('$app/navigation', async () => {
	const { applyTestGoto } = await import('../../../../tests/helpers/navigation.svelte');
	return {
		goto: (url: string | URL) => applyTestGoto(url),
		replaceState: (url: string | URL) => applyTestGoto(url),
		invalidate: vi.fn(),
		invalidateAll: vi.fn(),
		preloadCode: vi.fn(),
		preloadData: vi.fn(),
		beforeNavigate: vi.fn(),
		// The users are loaded after a navigation, which a component test never makes.
		afterNavigate: (callback: (navigation: unknown) => void) => callback({}),
		onNavigate: vi.fn(),
		pushState: vi.fn(),
		disableScrollHandling: vi.fn()
	};
});

vi.mock('$lib/url', async (importOriginal) => {
	const actual = await importOriginal<typeof import('$lib/url')>();
	const { applyTestGoto } = await import('../../../../tests/helpers/navigation.svelte');
	return {
		...actual,
		goto: (url: string | URL) => applyTestGoto(url),
		replaceState: (url: string | URL) => applyTestGoto(url)
	};
});

// The MCP and LLM audit logs filter by the users agents acted for the same way; they differ in the
// parameter that names the actor and in how the export form is opened.
const views: {
	name: string;
	component: Component;
	api: string;
	userParam: string;
	openExport(component: Record<string, unknown>): Promise<void>;
	exportPath: string;
}[] = [
	{
		name: 'AuditLogsPageContent',
		component: AuditLogsPageContent,
		api: '/api/mcp-audit-logs',
		userParam: 'actor',
		async openExport(component: Record<string, unknown>) {
			await (component.handleExportRequest as (type: string) => Promise<void>)('export');
			await page.getByRole('button', { name: 'Yes, Include Filters' }).click();
		},
		exportPath: '/audit-logs/mcp/exports'
	},
	{
		name: 'LlmAuditLogsContent',
		component: LlmAuditLogsContent,
		api: '/api/llm-audit-logs',
		userParam: 'user_id',
		async openExport(component: Record<string, unknown>) {
			await (component.openExportForm as (type: string) => Promise<void>)('export');
		},
		exportPath: '/audit-logs/llm/exports'
	}
];

beforeEach(() => profile.initialize(createMockProfile([Group.ADMIN])));

afterEach(() => {
	// Unmounted first, so that resetting the URL does not make it ask for anything after the handlers are reset.
	cleanup();
	(appPage.url as URL).pathname = '/';
	(appPage.url as URL).search = '';
	vi.restoreAllMocks();
});

function mockApis(api: string) {
	const auditLogs: URLSearchParams[] = [];
	const filterOptions: { filter: string; params: URLSearchParams }[] = [];
	vi.spyOn(UserService, 'listUsersIncludeDeleted').mockResolvedValue([
		{ id: '3', displayName: 'Ada Admin' } as OrgUser,
		{ id: '4', displayName: 'Bea Builder' } as OrgUser
	]);
	worker.use(
		http.get(api, ({ request }) => {
			auditLogs.push(new URL(request.url).searchParams);
			return HttpResponse.json({ items: [], total: 0 });
		}),
		http.get(`${api}/filter-options/:filter`, ({ request, params }) => {
			const filter = String(params.filter);
			filterOptions.push({ filter, params: new URL(request.url).searchParams });
			return HttpResponse.json({ options: filter === 'on_behalf_of' ? ['3', '4'] : [] });
		})
	);
	return { auditLogs, filterOptions };
}

function setParams(params: Record<string, string>) {
	for (const [key, value] of Object.entries(params)) {
		(appPage.url as URL).searchParams.set(key, value);
	}
}

const onBehalfOfPill = () => page.getByCSS('.filter-primary').filter({ hasText: 'On Behalf Of' });
const toggle = () => page.getByRole('checkbox', { name: 'Include actions on behalf of this user' });

describe.each(views)('$name on behalf of users', ({ component, api, userParam, ...view }) => {
	it('lists the users agents acted for by name, and asks for the one picked', async () => {
		const requests = mockApis(api);
		render(component);

		await page.getByRole('button', { name: 'Filters', exact: true }).click();
		await page.getByCSS('#filter-on_behalf_of').click();
		await page.getByRole('button', { name: 'Bea Builder', exact: true }).click();
		await page.getByRole('button', { name: 'Apply Filters', exact: true }).click();

		expect(appPage.url.searchParams.get('on_behalf_of')).toBe('4');
		await vi.waitFor(() => expect(requests.auditLogs.at(-1)?.get('on_behalf_of')).toBe('4'));
		await expect.element(onBehalfOfPill().getByText('Bea Builder')).toBeVisible();
	});

	it('reads the filter from the URL, with an agent as the actor, and narrows the other options', async () => {
		setParams({ [userParam]: 'agent:7', on_behalf_of: '3,4' });
		const requests = mockApis(api);
		render(component);

		await vi.waitFor(() => expect(requests.auditLogs.length).toBeGreaterThan(0));
		const params = requests.auditLogs.at(-1)!;
		expect(params.get(userParam)).toBe('agent:7');
		expect(params.get('on_behalf_of')).toBe('3,4');
		await expect.element(onBehalfOfPill().first()).toBeVisible();
		await expect.element(page.getByText('Bea Builder', { exact: true })).toBeVisible();

		await page.getByRole('button', { name: 'Filters', exact: true }).click();
		await vi.waitFor(() => {
			const byFilter = (name: string) => requests.filterOptions.filter((r) => r.filter === name);
			expect(byFilter(userParam)[0]?.params.get('on_behalf_of')).toBe('3,4');
			// The options of the filter itself are not narrowed by it.
			const own = byFilter('on_behalf_of');
			expect(own.length).toBeGreaterThan(0);
			expect(own.every(({ params }) => !params.has('on_behalf_of'))).toBe(true);
		});
	});

	it.each([
		{
			user: '3',
			include: true,
			sent: 'true'
		},
		{
			user: '3',
			include: false,
			sent: null
		},
		// An agent has no one to act for, so there is no toggle and the parameter is not sent.
		{
			user: 'agent:7',
			include: true,
			sent: null
		}
	])('includes what agents did for $user when asked: $include', async ({ user, include, sent }) => {
		setParams({ [userParam]: user, ...(include ? { include_on_behalf_of: 'true' } : {}) });
		const requests = mockApis(api);
		render(component);

		await vi.waitFor(() => expect(requests.auditLogs.length).toBeGreaterThan(0));
		const params = requests.auditLogs.at(-1)!;
		expect(params.get(userParam)).toBe(user);
		expect(params.get('include_on_behalf_of')).toBe(sent);
		if (user.startsWith('agent:')) {
			await expect.element(toggle()).not.toBeInTheDocument();
		} else if (include) {
			await expect.element(toggle()).toBeChecked();
		} else {
			await expect.element(toggle()).not.toBeChecked();
		}
	});

	it('carries the include on-behalf-of choice into the export form', async () => {
		setParams({ [userParam]: '3', include_on_behalf_of: 'true' });
		mockApis(api);
		worker.use(http.get('/api/storage-credentials', () => HttpResponse.json({ provider: 's3' })));
		const rendered = await render(component);
		await view.openExport(rendered.component as unknown as Record<string, unknown>);

		await vi.waitFor(() => expect(appPage.url.pathname).toBe(view.exportPath));
		expect(appPage.url.searchParams.get(userParam)).toBe('3');
		expect(appPage.url.searchParams.get('include_on_behalf_of')).toBe('true');
	});
});

describe('AuditLogsPageContent on behalf of users', () => {
	it('offers no on-behalf-of filter to basic users', async () => {
		profile.initialize(createMockProfile([]));
		mockApis('/api/mcp-audit-logs');
		render(AuditLogsPageContent);

		await page.getByRole('button', { name: 'Filters', exact: true }).click();
		await expect.element(page.getByCSS('#filter-operation')).toBeVisible();
		await expect.element(page.getByCSS('#filter-on_behalf_of')).not.toBeInTheDocument();
	});
});
