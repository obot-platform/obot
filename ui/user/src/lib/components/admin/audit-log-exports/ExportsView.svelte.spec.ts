import type { AuditLogExport } from '$lib/services/admin/types';
import { worker } from '../../../../tests/mocks/worker';
import ExportsView from './ExportsView.svelte';
import { http, HttpResponse } from 'msw';
import { expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

it('shows export history without a selection column', async () => {
	const exportJob: AuditLogExport = {
		id: 'export-1',
		name: 'January audit logs',
		type: 'mcp',
		bucket: 'audit',
		storageProvider: 's3',
		startTime: '2026-01-01T00:00:00Z',
		endTime: '2026-02-01T00:00:00Z',
		state: 'completed',
		createdAt: '2026-02-01T00:00:00Z'
	};
	worker.use(http.get('/api/audit-log-exports', () => HttpResponse.json({ items: [exportJob] })));

	render(ExportsView);

	await expect.element(page.getByText(exportJob.name)).toBeVisible();
	await expect.element(page.getByCSS('thead:not(.hidden) th').first()).toHaveTextContent('Name');
	await expect
		.element(page.getByRole('row').filter({ hasText: exportJob.name }).getByRole('button'))
		.not.toBeInTheDocument();
});
