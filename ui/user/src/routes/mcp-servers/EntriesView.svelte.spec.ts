import { mcpServersAndEntries, version } from '$lib/stores';
import { openUrl } from '$lib/utils';
import { createMCPCatalogEntry } from '../../tests/helpers/mcp';
import { preparePageData } from '../../tests/helpers/pageData';
import { getVersionResponse } from '../../tests/mocks/data';
import EntriesView from './EntriesView.svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

vi.mock('$lib/utils', async (importOriginal) => ({
	...(await importOriginal<typeof import('$lib/utils')>()),
	openUrl: vi.fn()
}));

const catalogEntry = createMCPCatalogEntry({ id: 'catalog-entry', name: 'Catalog Entry' });
const workspaceEntry = createMCPCatalogEntry({
	id: 'workspace-entry',
	name: 'Workspace Entry',
	powerUserWorkspaceID: 'ws-1'
});

async function renderEntriesView(readonly = false, entries = [catalogEntry, workspaceEntry]) {
	await preparePageData();
	mcpServersAndEntries.current = {
		entries,
		servers: [],
		userInstances: [],
		userConfiguredServers: [],
		loading: false,
		lastFetched: null,
		isInitialized: true
	};
	return render(EntriesView, { entity: 'catalog', id: 'default', readonly });
}

async function clickRow(name: string) {
	await page
		.getByRole('row')
		.filter({ hasText: name })
		.getByText(name, { exact: true })
		.click({ noWaitAfter: true });
}

describe('MCP Servers EntriesView', () => {
	beforeEach(() => {
		vi.mocked(openUrl).mockClear();
	});

	it('opens catalog entries without a workspace id', async () => {
		await renderEntriesView();

		await clickRow('Catalog Entry');

		expect(openUrl).toHaveBeenCalledWith('/mcp-servers/c/catalog-entry', false);
	});

	it('opens workspace-owned entries scoped to their workspace', async () => {
		await renderEntriesView();

		await clickRow('Workspace Entry');

		expect(openUrl).toHaveBeenCalledWith('/mcp-servers/c/workspace-entry?wid=ws-1', false);
	});

	it('omits unavailable row actions', async () => {
		await renderEntriesView(true);

		const row = page.getByRole('row').filter({ hasText: 'Catalog Entry' });
		await expect.element(row.getByRole('button', { name: 'Row actions' })).not.toBeInTheDocument();
		await expect.element(page.getByText('View Audit Logs')).not.toBeInTheDocument();
	});
});

describe('tunnel-required entries', () => {
	const requiredEntry = (remoteConfig: object) =>
		createMCPCatalogEntry({
			id: 'entry-acme',
			name: 'Acme Private',
			runtime: 'remote',
			sourceURL: 'https://github.com/acme/catalog',
			manifest: {
				entryKey: 'acme',
				remoteConfig: {
					fixedURL: 'https://internal.acme/mcp',
					tunnelRequired: true,
					...remoteConfig
				}
			}
		});

	// The list never holds an entry's assignment: Git can't set tunnelName, and detaching clears the assignment. So it can
	// only say a tunnel is required.
	it('marks synced entries that require a tunnel without warning', async () => {
		await renderEntriesView(false, [requiredEntry({})]);

		const badge = page
			.getByRole('row')
			.filter({ hasText: 'Acme Private' })
			.getByText('Tunnel required');
		await expect.element(badge).toBeVisible();
		await expect.element(badge).not.toHaveClass('badge-warning');
	});

	it('marks a detached entry that requires a tunnel without warning', async () => {
		await renderEntriesView(false, [{ ...requiredEntry({}), detached: true }]);

		const badge = page
			.getByRole('row')
			.filter({ hasText: 'Acme Private' })
			.getByText('Tunnel required');
		await expect.element(badge).toBeVisible();
		await expect.element(badge).not.toHaveClass('badge-warning');
	});
});

describe('remote-only mode', () => {
	it('marks hosted entries unavailable but keeps them openable', async () => {
		const remote = createMCPCatalogEntry({
			id: 'remote-entry',
			name: 'Remote Entry',
			runtime: 'remote'
		});
		await renderEntriesView(false, [catalogEntry, remote]);
		version.current = { ...getVersionResponse, engine: 'none' };

		const hostedRow = page.getByRole('row').filter({ hasText: 'Catalog Entry' });
		await expect.element(hostedRow.getByText('Unavailable', { exact: true })).toBeVisible();
		const remoteRow = page.getByRole('row').filter({ hasText: 'Remote Entry' });
		await expect
			.element(remoteRow.getByText('Unavailable', { exact: true }))
			.not.toBeInTheDocument();

		await hostedRow.getByText('Unavailable', { exact: true }).click({ noWaitAfter: true });
		expect(openUrl).toHaveBeenCalledWith('/mcp-servers/c/catalog-entry', false);
		version.current = getVersionResponse;
	});
});
