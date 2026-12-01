import { page as appPage } from '$app/state';
import { Group } from '$lib/services';
import { applyTestGoto } from '../../../../tests/helpers/navigation.svelte';
import { createMockProfile, preparePageData } from '../../../../tests/helpers/pageData';
import { worker } from '../../../../tests/mocks/worker';
import ExportsPage from './ExportsPage.svelte';
import { http, HttpResponse } from 'msw';
import { beforeEach, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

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
		afterNavigate: vi.fn(),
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

const basePath = '/audit-logs/mcp/exports';

beforeEach(async () => {
	await preparePageData({ profile: createMockProfile([Group.ADMIN]) });
	worker.use(
		http.get('/api/audit-log-exports', () =>
			HttpResponse.json({
				items: [
					{
						id: 'job-1',
						name: 'Completed export',
						state: 'completed',
						createdAt: '2026-11-20T12:00:00Z'
					}
				]
			})
		),
		http.get('/api/scheduled-audit-log-exports', () =>
			HttpResponse.json({
				items: [
					{
						id: 'schedule-1',
						name: 'Daily export',
						enabled: true,
						schedule: { interval: 'daily', hour: 3, minute: 0 }
					}
				]
			})
		),
		http.get('/api/storage-credentials', () => HttpResponse.json({}))
	);
});

function renderExportsPage() {
	return render(ExportsPage, { logType: 'mcp', title: 'MCP Exports', pageTitle: 'MCP Exports' });
}

it('shows the view that the URL names, as the browser moves back and forward', async () => {
	await applyTestGoto(`${basePath}?view=scheduled`);
	await renderExportsPage();
	await expect.element(page.getByText('Daily export', { exact: true })).toBeVisible();

	// The browser's back button changes only the URL.
	await applyTestGoto(`${basePath}?view=exports`);
	await expect.element(page.getByText('Completed export', { exact: true })).toBeVisible();
	await expect.element(page.getByText('Daily export', { exact: true })).not.toBeInTheDocument();
});

it('returns to the view it came from when a form closes', async () => {
	await applyTestGoto(`${basePath}?view=scheduled`);
	await renderExportsPage();
	await expect.element(page.getByText('Daily export', { exact: true })).toBeVisible();

	await page.getByRole('button', { name: 'Configure Storage' }).click();
	await expect.element(page.getByText('Storage Provider')).toBeVisible();
	expect(appPage.url.searchParams.get('form')).toBe('storage');

	await page.getByRole('button', { name: 'Cancel' }).click();
	await expect.element(page.getByText('Daily export', { exact: true })).toBeVisible();
	expect(appPage.url.searchParams.get('view')).toBe('scheduled');
	expect(appPage.url.searchParams.has('form')).toBe(false);
});

it('ignores a form that the URL names but the page does not have', async () => {
	await applyTestGoto(`${basePath}?form=unknown`);
	await renderExportsPage();
	await expect.element(page.getByText('Completed export', { exact: true })).toBeVisible();
});
