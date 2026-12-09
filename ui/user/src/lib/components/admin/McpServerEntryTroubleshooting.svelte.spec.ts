import { Group } from '$lib/services';
import { profile } from '$lib/stores';
import { createMCPCatalogEntry } from '../../../tests/helpers/mcp';
import { createMockProfile } from '../../../tests/helpers/pageData';
import { worker } from '../../../tests/mocks/worker';
import McpServerEntryTroubleshooting from './McpServerEntryTroubleshooting.svelte';
import { HttpResponse, http } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const BASE = '/api/mcp-catalogs/default/entries/entry1/oauth-debugger';
const EXPLAINER =
	'The OAuth debugger runs against a temporary instance of this entry, built from the configuration you enter. Header values are not sent while debugging OAuth, so a placeholder is enough. Nothing is saved: reloading the page starts over.';
const NOT_SUPPORTED =
	'This MCP server does not use OAuth, so there is no OAuth flow to troubleshoot.';

const oauthMetadata = {
	authorizationServerUrl: 'https://auth.example.com/.well-known/oauth-authorization-server',
	authorizationServerMetadata: {
		authorization_endpoint: 'https://auth.example.com/authorize',
		token_endpoint: 'https://auth.example.com/token'
	}
};

function createEntry(withHeader: boolean) {
	return createMCPCatalogEntry({
		id: 'entry1',
		name: 'Remote Entry',
		runtime: 'remote',
		manifest: {
			remoteConfig: { hostname: 'mcp.example.com' },
			...(withHeader
				? {
						config: [
							{
								name: 'API Key',
								description: 'The API key',
								key: 'X-API-Key',
								value: '',
								sensitive: false,
								required: true,
								usage: 'header' as const
							}
						]
					}
				: {})
		}
	});
}

// Records the body of every debugger step request.
function mockDebugger(metadata: () => Response) {
	const requests: { step: string; body: Record<string, unknown> }[] = [];
	const record = (step: string, response: () => Response) =>
		http.post(`${BASE}/${step}`, async ({ request }) => {
			requests.push({ step, body: (await request.json()) as Record<string, unknown> });
			return response();
		});
	worker.use(
		record('metadata', metadata),
		record('client', () =>
			HttpResponse.json({ state: 'state1', client: { client_id: 'debugger-client' } })
		),
		record('authorization-url', () =>
			HttpResponse.json({ oauthURL: 'https://auth.example.com/authorize?state=state1' })
		),
		record('token', () =>
			HttpResponse.json({ access_token: 'acces...', token_type: 'Bearer', expires_in: 3600 })
		)
	);
	return requests;
}

async function renderTroubleshooting(withHeader = true) {
	await render(McpServerEntryTroubleshooting, {
		entry: createEntry(withHeader),
		id: 'default',
		entity: 'catalog'
	});
}

async function fillConfiguration(url: string) {
	const apiKey = page.getByLabelText('API Key');
	if (await apiKey.query()) {
		await apiKey.fill('placeholder');
	}
	await page.getByLabelText('URL').fill(url);
	await page.getByRole('button', { name: 'Start OAuth Debugging' }).last().click();
}

describe('McpServerEntryTroubleshooting for a catalog entry', () => {
	beforeEach(() => {
		profile.current = createMockProfile();
	});

	it('debugs a temporary instance built from the configuration form', async () => {
		const requests = mockDebugger(() => HttpResponse.json(oauthMetadata));
		const storage = { local: localStorage.length, session: sessionStorage.length };
		const search = location.search;
		await renderTroubleshooting();

		await expect.element(page.getByText(EXPLAINER)).toBeVisible();
		await expect.element(page.getByText('Select Deployment')).not.toBeInTheDocument();

		await page.getByRole('button', { name: 'Start OAuth Debugging' }).click();
		await fillConfiguration('https://mcp.example.com/mcp');

		const continueButton = page.getByRole('button', { name: 'Continue Next Step' });
		await expect.element(continueButton).toBeEnabled();
		await continueButton.click();
		await vi.waitFor(() => expect(requests.map((r) => r.step)).toContain('client'));
		await expect.element(continueButton).toBeEnabled();
		await continueButton.click();
		await expect.element(page.getByRole('link', { name: 'Get Authorization Code' })).toBeVisible();
		await page.getByLabelText('Enter the authorization code here:').fill('code1');
		await continueButton.click();
		await vi.waitFor(() => expect(requests.map((r) => r.step)).toContain('token'));

		const config = { config: { 'X-API-Key': 'placeholder' }, url: 'https://mcp.example.com/mcp' };
		expect(requests.map((r) => r.step)).toEqual([
			'metadata',
			'client',
			'authorization-url',
			'token'
		]);
		for (const { body } of requests) {
			expect(body).toMatchObject(config);
		}
		expect(requests[3].body).toMatchObject({ state: 'state1', code: 'code1' });

		// The configuration stays in memory.
		expect(localStorage.length).toBe(storage.local);
		expect(sessionStorage.length).toBe(storage.session);
		expect(location.search).toBe(search);
	});

	it('restarts the debugger from a changed configuration', async () => {
		const requests = mockDebugger(() => HttpResponse.json(oauthMetadata));
		await renderTroubleshooting();

		await page.getByRole('button', { name: 'Start OAuth Debugging' }).click();
		await fillConfiguration('https://mcp.example.com/one');
		await expect.element(page.getByRole('button', { name: 'Continue Next Step' })).toBeEnabled();

		await page.getByRole('button', { name: 'Change Configuration' }).click();
		await fillConfiguration('https://mcp.example.com/two');
		await vi.waitFor(() => expect(requests).toHaveLength(2));
		expect(requests[1].body).toMatchObject({ url: 'https://mcp.example.com/two' });

		await page.getByRole('button', { name: 'Continue Next Step' }).click();
		await vi.waitFor(() => expect(requests).toHaveLength(3));
		expect(requests[2]).toMatchObject({
			step: 'client',
			body: { url: 'https://mcp.example.com/two' }
		});
	});

	it('shows a metadata error in the metadata step', async () => {
		mockDebugger(() =>
			HttpResponse.json({ message: 'failed to discover OAuth metadata: boom' }, { status: 400 })
		);
		await renderTroubleshooting();

		await page.getByRole('button', { name: 'Start OAuth Debugging' }).click();
		await fillConfiguration('https://mcp.example.com/mcp');

		// The step shows the error as the server returned it.
		await expect.element(page.getByText(/failed to discover OAuth metadata: boom/)).toBeVisible();
		await expect.element(page.getByRole('button', { name: 'Continue Next Step' })).toBeDisabled();
		await expect.element(page.getByRole('button', { name: 'Change Configuration' })).toBeEnabled();
	});

	it('reports a server that does not use OAuth', async () => {
		mockDebugger(() => HttpResponse.json({}));
		await renderTroubleshooting();

		await page.getByRole('button', { name: 'Start OAuth Debugging' }).click();
		await fillConfiguration('https://mcp.example.com/mcp');

		await expect.element(page.getByText(NOT_SUPPORTED)).toBeVisible();
	});

	it('starts directly when the entry has nothing to configure', async () => {
		const requests = mockDebugger(() => HttpResponse.json(oauthMetadata));
		await render(McpServerEntryTroubleshooting, {
			entry: createMCPCatalogEntry({
				id: 'entry1',
				name: 'Remote Entry',
				runtime: 'remote',
				manifest: { remoteConfig: { fixedURL: 'https://mcp.example.com/mcp' } }
			}),
			id: 'default',
			entity: 'catalog'
		});

		await page.getByRole('button', { name: 'Start OAuth Debugging' }).click();

		await expect.element(page.getByRole('button', { name: 'Continue Next Step' })).toBeEnabled();
		await expect.element(page.getByLabelText('URL')).not.toBeInTheDocument();
		expect(requests).toEqual([{ step: 'metadata', body: { config: {} } }]);
	});

	it('shows read-only administrators a note instead of the debugger', async () => {
		profile.current = createMockProfile([Group.ADMIN_READONLY]);
		const requests = mockDebugger(() => HttpResponse.json(oauthMetadata));
		await renderTroubleshooting();

		await expect.element(page.getByText(EXPLAINER)).toBeVisible();
		await expect
			.element(page.getByText('Read-only administrators cannot run the OAuth debugger.'))
			.toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Start OAuth Debugging' }))
			.not.toBeInTheDocument();
		expect(requests).toHaveLength(0);
	});
});
