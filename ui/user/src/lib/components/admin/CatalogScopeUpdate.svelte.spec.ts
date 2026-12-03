import { CATALOG_SERVER_FIELD_IDS } from '$lib/constants';
import type { MCPCatalogEntry } from '$lib/services';
import { createMCPCatalogEntryResponse } from '../../../tests/mocks/data';
import { worker } from '../../../tests/mocks/worker';
import CatalogServerForm from './CatalogServerForm.svelte';
import { http, HttpResponse } from 'msw';
import { expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

it('updates an existing entry with custom scopes immediately after typing', async () => {
	const entry: MCPCatalogEntry = {
		...createMCPCatalogEntryResponse,
		manifest: {
			name: 'Gmail',
			shortDescription: 'Gmail MCP',
			runtime: 'remote',
			remoteConfig: { fixedURL: 'https://example.com/mcp', scopes: ['read'] }
		}
	};
	const update = vi.fn();
	worker.use(
		http.put('/api/mcp-catalogs/test/entries/:id', async ({ request }) => {
			update(await request.json());
			return HttpResponse.json(entry);
		})
	);
	await render(CatalogServerForm, { id: 'test', entity: 'catalog', entry });
	const rows = page.getByRole('textbox', { name: 'Custom scope' });
	await rows.first().fill('custom.one');
	await rows.nth(1).fill('custom.two');
	await page.getByCSS('#' + CATALOG_SERVER_FIELD_IDS.submitBtn).click();
	await vi.waitFor(() =>
		expect(update).toHaveBeenCalledWith(
			expect.objectContaining({
				remoteConfig: expect.objectContaining({ scopes: ['read', 'custom.one', 'custom.two'] })
			})
		)
	);
});
