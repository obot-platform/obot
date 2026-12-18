import { Group } from '$lib/services';
import { createMCPCatalogEntry, createMCPCatalogServer } from '../../../tests/helpers/mcp';
import { createMockProfile, preparePageData } from '../../../tests/helpers/pageData';
import { worker } from '../../../tests/mocks/worker';
import McpServerEntryForm from './McpServerEntryForm.svelte';
import { HttpResponse, http } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

describe('MCP server entry OAuth management', () => {
	it('shows configured credentials and allows an administrator to clear them', async () => {
		await preparePageData();
		const entry = createMCPCatalogEntry({
			id: 'salesforce',
			name: 'Salesforce',
			runtime: 'remote',
			oauthCredentialConfigured: true,
			manifest: { remoteConfig: { fixedURL: 'https://example.com/mcp', staticOAuthRequired: true } }
		});
		const deleted = vi.fn();
		worker.use(
			http.get('/api/mcp-catalogs/default/entries/salesforce/oauth-credentials', () =>
				HttpResponse.json({ configured: true, clientID: 'salesforce-client' })
			),
			http.delete('/api/mcp-catalogs/default/entries/salesforce/oauth-credentials', () => {
				deleted();
				return new HttpResponse(null, { status: 204 });
			})
		);

		render(McpServerEntryForm, { entry, id: 'default', entity: 'catalog', type: 'remote' });
		await expect.element(page.getByText('OAuth credentials configured')).toBeVisible();
		await page.getByRole('button', { name: 'Manage OAuth Credentials' }).click();
		await expect.element(page.getByRole('button', { name: 'Clear Credentials' })).toBeVisible();
		await page.getByRole('button', { name: 'Clear Credentials' }).click({ force: true });
		await page.getByRole('button', { name: "Yes, I'm sure" }).click();
		await vi.waitFor(() => expect(deleted).toHaveBeenCalledOnce());
		await expect.element(page.getByText('Requires OAuth Config')).toBeVisible();
	});
});

it('resumes the same temporary tool preview after CLI authentication', async () => {
	await preparePageData();
	const entry = createMCPCatalogEntry({
		id: 'local-preview',
		name: 'Local Preview',
		runtime: 'remote',
		manifest: { remoteConfig: { fixedURL: 'https://mcp.example', localhostCallbackEnabled: true } }
	});
	const preview = vi.fn();
	const oauth = vi.fn();
	const path = '/api/mcp-catalogs/default/entries/local-preview/generate-tool-previews';
	worker.use(
		http.post(path, async ({ request }) => {
			preview(await request.json());
			if (preview.mock.calls.length === 1)
				return HttpResponse.json(
					{ message: 'MCP server requires OAuth authentication' },
					{ status: 400 }
				);
			return HttpResponse.json({
				...entry,
				manifest: {
					...entry.manifest,
					toolPreview: [{ id: 'search', name: 'search', description: 'Search' }]
				}
			});
		}),
		http.post(path + '/oauth-url', async ({ request }) => {
			oauth(await request.json());
			return HttpResponse.json({
				oauthURL: `${window.location.origin}/oauth/mcp/login/catalog-preview`
			});
		})
	);
	render(McpServerEntryForm, {
		entry,
		id: 'default',
		entity: 'catalog',
		type: 'remote',
		isDialogView: true
	});
	await page.getByRole('button', { name: 'Tools', exact: true }).click();
	await page.getByRole('button', { name: 'Populate Tool Preview' }).click();
	await expect
		.element(page.getByLabelText('Authentication command'))
		.toHaveTextContent(
			`obot mcp login "${window.location.origin}/oauth/mcp/login/catalog-preview"`
		);
	await expect
		.element(page.getByRole('link', { name: 'Authenticate', exact: true }))
		.not.toBeInTheDocument();
	worker.use(http.get('*/oauth/mcp/login/:state', () => new HttpResponse(null, { status: 400 })));
	document.dispatchEvent(new Event('visibilitychange'));
	await expect.element(page.getByText('search', { exact: true }).first()).toBeVisible();
	expect(preview).toHaveBeenCalledTimes(2);
	expect(oauth.mock.calls[0]).toEqual(preview.mock.calls[0]);
	expect(preview.mock.calls[1]).toEqual(preview.mock.calls[0]);
});

beforeEach(() => {
	worker.use(http.get('*/oauth/mcp/login/:state', () => HttpResponse.json({})));
});

it('keeps local login mounted and avoids a preview loop after a consumed attempt fails', async () => {
	await preparePageData();
	const entry = createMCPCatalogEntry({
		id: 'local-preview-error',
		name: 'Local Preview',
		runtime: 'remote',
		manifest: { remoteConfig: { fixedURL: 'https://mcp.example', localhostCallbackEnabled: true } }
	});
	let calls = 0;
	let consumed = false;
	let finishPreview!: () => void;
	const pendingPreview = new Promise<void>((resolve) => {
		finishPreview = resolve;
	});
	const path = '/api/mcp-catalogs/default/entries/local-preview-error/generate-tool-previews';
	worker.use(
		http.post(path, async () => {
			calls++;
			if (calls === 1)
				return HttpResponse.json(
					{ message: 'MCP server requires OAuth authentication' },
					{ status: 400 }
				);
			await pendingPreview;
			return HttpResponse.json({ message: 'Tool preview unavailable' }, { status: 503 });
		}),
		http.post(path + '/oauth-url', () =>
			HttpResponse.json({ oauthURL: '/oauth/mcp/login/preview-error' })
		),
		http.get('*/oauth/mcp/login/preview-error', () =>
			consumed ? new HttpResponse(null, { status: 400 }) : HttpResponse.json({ expiresIn: 600 })
		)
	);
	await render(McpServerEntryForm, {
		entry,
		id: 'default',
		entity: 'catalog',
		type: 'remote',
		isDialogView: true
	});
	await page.getByRole('button', { name: 'Tools', exact: true }).click();
	await page.getByRole('button', { name: 'Populate Tool Preview' }).click();
	await expect.element(page.getByLabelText('Authentication command')).toBeVisible();
	const command = page.getByLabelText('Authentication command').element();
	consumed = true;
	await vi.waitFor(() => expect(calls).toBe(2));
	try {
		expect(command.isConnected).toBe(true);
		await expect
			.element(page.getByRole('button', { name: 'Generate new command', exact: true }))
			.toBeDisabled();
	} finally {
		finishPreview();
	}
	await expect
		.element(page.getByText('Tool preview unavailable', { exact: false }).first())
		.toBeVisible();
	await new Promise((resolve) => setTimeout(resolve, 100));
	expect(calls).toBe(2);
	expect(page.getByLabelText('Authentication command').element()).toBe(command);
	await page.getByRole('button', { name: 'Generate new command', exact: true }).click();
	await vi.waitFor(() => expect(calls).toBe(3));
});

it('shows read-only admins the tool preview instead of connecting for live tools', async () => {
	await preparePageData({
		profile: createMockProfile([Group.ADMIN_READONLY, Group.USER])
	});
	const server = createMCPCatalogServer({
		id: 'ms1shared',
		name: 'Shared Server',
		userID: 'another-user',
		serverUserType: 'multiUser',
		manifest: {
			toolPreview: [{ id: 'lookup', name: 'lookup', description: 'Look something up' }]
		}
	});
	const liveTools = vi.fn();
	worker.use(
		http.get('*/api/all-mcps/servers/:id/tools', () => {
			liveTools();
			return HttpResponse.json([]);
		}),
		http.get('*/api/mcp-catalogs/default/servers/ms1shared/instances', () =>
			HttpResponse.json({ items: [] })
		)
	);

	render(McpServerEntryForm, {
		entry: server,
		id: 'default',
		entity: 'catalog',
		readonly: true,
		isDialogView: true
	});
	await page.getByRole('button', { name: 'Tools', exact: true }).click();
	await expect.element(page.getByText('lookup', { exact: true }).first()).toBeVisible();
	expect(liveTools).not.toHaveBeenCalled();
});

it('still shows read-only admins live tools for their own deployment', async () => {
	const profile = createMockProfile([Group.ADMIN_READONLY, Group.USER]);
	await preparePageData({ profile });
	const entry = createMCPCatalogEntry({ id: 'own-entry', name: 'Own Entry' });
	const ownDeployment = createMCPCatalogServer({
		id: 'ms1own',
		name: 'Own Deployment',
		userID: profile.id,
		catalogEntryID: entry.id
	});
	const liveTools = vi.fn();
	worker.use(
		http.get('*/api/all-mcps/servers/:id/tools', ({ params }) => {
			liveTools(params.id);
			return HttpResponse.json([{ id: 'live-tool', name: 'live-tool', description: '' }]);
		})
	);

	render(McpServerEntryForm, {
		entry,
		server: ownDeployment,
		id: 'default',
		entity: 'catalog',
		readonly: true,
		isDialogView: true
	});
	await page.getByRole('button', { name: 'Tools', exact: true }).click();
	await expect.element(page.getByText('live-tool', { exact: true }).first()).toBeVisible();
	expect(liveTools).toHaveBeenCalledWith('ms1own');
});

describe('synced entry tunnel assignment', () => {
	const sourceURL = 'https://github.com/acme/catalog';
	const fixedURL = 'https://internal.acme/mcp';
	const tunnelPath = '/api/mcp-catalogs/default/entries/by-key/acme/tunnel';

	function syncedEntry(remoteConfig: object = { tunnelRequired: true }) {
		return createMCPCatalogEntry({
			id: 'acme-entry',
			name: 'Acme',
			runtime: 'remote',
			sourceURL,
			manifest: { entryKey: 'acme', remoteConfig: { fixedURL, ...remoteConfig } }
		});
	}

	function mockAssignment(response: Response | object) {
		worker.use(
			http.get('/api/mcp-tunnels', () =>
				HttpResponse.json({ items: [{ id: 't1', manifest: { displayName: 'Tunnel One' } }] })
			),
			http.get(tunnelPath, () =>
				response instanceof Response ? response : HttpResponse.json(response)
			)
		);
	}

	const valid = { tunnelName: 't1', expectedURL: fixedURL, currentURL: fixedURL, valid: true };

	async function renderEntry(
		entry = syncedEntry(),
		profile = createMockProfile([Group.ADMIN]),
		isDialogView = false
	) {
		await preparePageData({ profile });
		render(McpServerEntryForm, {
			entry,
			id: 'default',
			entity: 'catalog',
			type: 'remote',
			// Pages open Git-synced entries read-only.
			readonly: true,
			isDialogView
		});
	}

	it('warns when a required tunnel is not assigned', async () => {
		mockAssignment(HttpResponse.json({}, { status: 404 }));
		await renderEntry();

		await expect.element(page.getByText('MCP tunnel assignment required')).toBeVisible();
		await expect.element(page.getByRole('button', { name: 'Assign tunnel' })).toBeVisible();
	});

	it('shows the assigned tunnel when valid', async () => {
		mockAssignment(valid);
		await renderEntry();

		await expect.element(page.getByText('Routed through tunnel t1')).toBeVisible();
		await expect.element(page.getByRole('button', { name: 'Manage tunnel' })).toBeVisible();
		await expect.element(page.getByText('MCP tunnel assignment required')).not.toBeInTheDocument();
	});

	it('warns with the reason when the assignment is invalid', async () => {
		mockAssignment({ ...valid, valid: false, reason: 'tunnel t1 was deleted' });
		await renderEntry();

		await expect.element(page.getByText('MCP tunnel assignment needs attention')).toBeVisible();
		await expect.element(page.getByText('tunnel t1 was deleted').first()).toBeVisible();
	});

	it('says the assignment could not be loaded when the read fails', async () => {
		mockAssignment(HttpResponse.json({ error: 'database unavailable' }, { status: 500 }));
		await renderEntry();

		await expect.element(page.getByText('MCP tunnel assignment needs attention')).toBeVisible();
		await expect
			.element(page.getByText(/Couldn't load the tunnel assignment: .*database unavailable/))
			.toBeVisible();
	});

	it('the banner button opens the tunnel picker', async () => {
		mockAssignment(HttpResponse.json({}, { status: 404 }));
		// The dialog view switches tabs without navigation, which component tests cannot perform.
		await renderEntry(syncedEntry(), createMockProfile([Group.ADMIN]), true);

		await page.getByRole('button', { name: 'Assign tunnel' }).click();

		await expect.element(page.getByRole('combobox', { name: 'Tunnel' })).toBeVisible();
		await expect.element(page.getByRole('combobox', { name: 'Tunnel' })).toHaveFocus();
	});

	it('the banner button expands a collapsed Advanced Configuration', async () => {
		mockAssignment(HttpResponse.json({}, { status: 404 }));
		await renderEntry(syncedEntry(), createMockProfile([Group.ADMIN]), true);

		await page.getByRole('button', { name: 'Configuration', exact: true }).click();
		await page.getByRole('button', { name: 'Hide Advanced Configuration' }).click();
		await expect.element(page.getByRole('combobox', { name: 'Tunnel' })).not.toBeInTheDocument();

		await page.getByRole('button', { name: 'Assign tunnel' }).click();

		await expect.element(page.getByRole('combobox', { name: 'Tunnel' })).toHaveFocus();
	});

	it('a later visit to Configuration does not move focus to the picker again', async () => {
		mockAssignment(HttpResponse.json({}, { status: 404 }));
		await renderEntry(syncedEntry(), createMockProfile([Group.ADMIN]), true);

		await page.getByRole('button', { name: 'Assign tunnel' }).click();
		await expect.element(page.getByRole('combobox', { name: 'Tunnel' })).toHaveFocus();

		await page.getByRole('button', { name: 'Overview', exact: true }).click();
		await page.getByRole('button', { name: 'Configuration', exact: true }).click();

		await expect.element(page.getByRole('combobox', { name: 'Tunnel' })).toBeVisible();
		await expect.element(page.getByRole('combobox', { name: 'Tunnel' })).not.toHaveFocus();
	});

	it('hides the banner button when Configuration is not available', async () => {
		mockAssignment(HttpResponse.json({}, { status: 404 }));
		await preparePageData({ profile: createMockProfile([Group.ADMIN]) });
		render(McpServerEntryForm, {
			entry: syncedEntry(),
			id: 'default',
			entity: 'catalog',
			type: 'remote',
			limitViews: ['overview', 'tools']
		});

		await expect.element(page.getByText('MCP tunnel assignment required')).toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Assign tunnel' }))
			.not.toBeInTheDocument();
	});

	it('no banner without tunnelRequired', async () => {
		mockAssignment(valid);
		await renderEntry(syncedEntry({}));

		await expect
			.element(page.getByRole('button', { name: 'Manage tunnel' }))
			.not.toBeInTheDocument();
		await expect.element(page.getByText('MCP tunnel assignment required')).not.toBeInTheDocument();
	});

	it('a detached entry says it holds no assignment instead of asking for one', async () => {
		const get = vi.fn();
		worker.use(
			http.get(tunnelPath, () => {
				get();
				return HttpResponse.json({}, { status: 404 });
			})
		);
		await renderEntry({ ...syncedEntry(), detached: true });

		await expect
			.element(page.getByText('Detached entries hold no tunnel assignment'))
			.toBeVisible();
		await expect
			.element(page.getByText(/vMCPs already using it keep their current tunnel/))
			.toBeVisible();
		await expect.element(page.getByText('MCP tunnel assignment required')).not.toBeInTheDocument();
		await expect
			.element(page.getByRole('button', { name: /^(Assign|Manage) tunnel$/ }))
			.not.toBeInTheDocument();
		expect(get).not.toHaveBeenCalled();
	});

	it('auditors still see that a tunnel is required', async () => {
		const get = vi.fn();
		worker.use(
			http.get(tunnelPath, () => {
				get();
				return HttpResponse.json({}, { status: 403 });
			})
		);
		await renderEntry(syncedEntry(), createMockProfile([Group.AUDITOR, Group.USER]));

		await expect.element(page.getByText('MCP tunnel assignment required')).toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Assign tunnel' }))
			.not.toBeInTheDocument();
		expect(get).not.toHaveBeenCalled();
	});
});
