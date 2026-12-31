import type { MCPCatalog } from '$lib/services';
import SourceUrlsView from './SourceUrlsView.svelte';
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const catalog: MCPCatalog = {
	id: 'default',
	displayName: 'Default',
	allowedUserIDs: [],
	sourceURLs: ['https://github.com/acme/hosted', 'https://github.com/acme/remote'],
	skippedHostedEntries: { 'https://github.com/acme/hosted': 3 }
};

describe('source sync warnings', () => {
	it('notes the hosted entries a source has in remote-only mode', async () => {
		render(SourceUrlsView, { catalog, readonly: true });

		const hostedRow = page.getByRole('row').filter({ hasText: 'acme/hosted' });
		await expect
			.element(hostedRow.getByRole('img', { name: /includes 3 hosted MCP servers/ }))
			.toBeVisible();
		const remoteRow = page.getByRole('row').filter({ hasText: 'acme/remote' });
		await expect
			.element(remoteRow.getByRole('img', { name: /hosted MCP servers/ }))
			.not.toBeInTheDocument();
	});
});
