import { Group } from '$lib/services';
import { profile } from '$lib/stores';
import { createMCPCatalogEntry } from '../../../tests/helpers/mcp';
import { createMockProfile } from '../../../tests/helpers/pageData';
import { worker } from '../../../tests/mocks/worker';
import CatalogServerForm from './CatalogServerForm.svelte';
import { SyncedTunnelAssignment } from './syncedTunnelAssignment.svelte';
import { http, HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const sourceURL = 'https://github.com/acme/catalog';
const fixedURL = 'https://internal.acme/mcp';
const tunnelPath = '/api/mcp-catalogs/default/entries/by-key/acme/tunnel';

const assigned = (tunnelName = 't1', extra: object = {}) => ({
	tunnelName,
	expectedURL: fixedURL,
	currentURL: fixedURL,
	valid: true,
	...extra
});

function syncedEntry(overrides: object = {}) {
	return createMCPCatalogEntry({
		id: 'acme-entry',
		name: 'Acme',
		runtime: 'remote',
		sourceURL,
		manifest: { entryKey: 'acme', remoteConfig: { fixedURL } },
		...overrides
	});
}

function mockAssignment(initial?: object) {
	let current = initial;
	const put = vi.fn();
	const del = vi.fn();
	const get = vi.fn();
	worker.use(
		http.get(tunnelPath, () => {
			get();
			return current ? HttpResponse.json(current) : HttpResponse.json({}, { status: 404 });
		}),
		http.put(tunnelPath, async ({ request }) => {
			const body = (await request.json()) as { tunnelName: string; expectedURL: string };
			put(body);
			current = assigned(body.tunnelName, { expectedURL: body.expectedURL });
			return HttpResponse.json(current);
		}),
		http.delete(tunnelPath, () => {
			del();
			current = undefined;
			return new HttpResponse(null, { status: 204 });
		})
	);
	return { put, del, get };
}

async function renderSynced(entry = syncedEntry(), { readonly = true, synced = true } = {}) {
	const syncedTunnel = synced ? new SyncedTunnelAssignment('default', entry) : undefined;
	await syncedTunnel?.load();
	await render(CatalogServerForm, {
		id: 'default',
		entity: 'catalog',
		type: 'remote',
		entry,
		readonly,
		syncedTunnel
	});
}

const picker = () => page.getByRole('combobox', { name: 'Tunnel' });
const routeNote = /only work through the route they were authorized on/;
const urlNote = /bound to the URL they were authorized for/;

async function pickTunnel(name: string) {
	await picker().click();
	await page.getByRole('button', { name, exact: true }).click();
}

beforeEach(() => {
	profile.initialize(createMockProfile([Group.ADMIN]));
	worker.use(
		http.get('/api/mcp-catalogs/default/access-control-rules', () => HttpResponse.json([])),
		http.get('/api/mcp-tunnels', () =>
			HttpResponse.json({
				items: [
					{ id: 't1', manifest: { displayName: 'Tunnel One' } },
					{ id: 't2', manifest: { displayName: 'Tunnel Two' } }
				]
			})
		)
	);
});

describe('synced catalog entry tunnel picker', () => {
	it('enables the tunnel picker on a synced entry for administrators', async () => {
		mockAssignment(assigned());
		await renderSynced();

		await expect.element(picker()).toHaveTextContent('Tunnel One');
		await expect.element(picker()).toHaveAttribute('tabindex', '0');
		await expect.element(page.getByCSS('#remote-url')).toBeDisabled();
	});

	it('assigns a tunnel after confirmation', async () => {
		const { put } = mockAssignment(assigned());
		await renderSynced();

		await pickTunnel('Tunnel Two');
		// Changing tunnels changes the route that OAuth grants are bound to.
		await expect.element(page.getByText(routeNote)).toBeVisible();
		await page.getByRole('button', { name: 'Change tunnel' }).click();

		await vi.waitFor(() =>
			expect(put).toHaveBeenCalledExactlyOnceWith({ tunnelName: 't2', expectedURL: fixedURL })
		);
		await expect.element(picker()).toHaveTextContent('Tunnel Two');
	});

	it('cancelling the confirmation sends nothing', async () => {
		const { put } = mockAssignment(assigned());
		await renderSynced();

		await pickTunnel('Tunnel Two');
		await page.getByRole('button', { name: 'Cancel' }).click();

		expect(put).not.toHaveBeenCalled();
		await expect.element(picker()).toHaveTextContent('Tunnel One');
	});

	it('shows the server error and keeps the saved tunnel when the PUT is rejected', async () => {
		mockAssignment(assigned());
		worker.use(
			http.put(tunnelPath, () =>
				HttpResponse.json(
					{ error: 'invalid tunnel assignment: tunnel t2 does not allow this URL' },
					{ status: 400 }
				)
			)
		);
		await renderSynced();

		await pickTunnel('Tunnel Two');
		await page.getByRole('button', { name: 'Change tunnel' }).click();

		await expect.element(page.getByText(/tunnel t2 does not allow this URL/)).toBeVisible();
		await expect.element(picker()).toHaveTextContent('Tunnel One');
	});

	it('clears the tunnel after confirmation', async () => {
		const { del } = mockAssignment(assigned());
		await renderSynced();

		await page.getByRole('button', { name: 'Remove tunnel' }).click();
		await expect.element(page.getByText(routeNote)).toBeVisible();
		await page.getByRole('button', { name: 'Remove tunnel' }).last().click();

		await vi.waitFor(() => expect(del).toHaveBeenCalledOnce());
		await expect.element(page.getByText('No tunnel assigned.')).toBeVisible();
	});

	it('offers to approve a changed Git URL', async () => {
		const { put } = mockAssignment(
			assigned('t1', {
				expectedURL: 'https://old.acme/mcp',
				valid: false,
				reason: 'expectedURL must match the current Git catalog entry fixedURL'
			})
		);
		await renderSynced();

		await expect.element(page.getByText(/changed to https:\/\/internal\.acme\/mcp/)).toBeVisible();
		await page.getByRole('button', { name: 'Approve new URL' }).click();
		// The tunnel, and so the route, stays the same; grants are also bound to the URL, which changes.
		await expect.element(page.getByText(urlNote)).toBeVisible();
		await expect.element(page.getByText(routeNote)).not.toBeInTheDocument();
		await page.getByRole('button', { name: 'Approve new URL' }).last().click();

		await vi.waitFor(() =>
			expect(put).toHaveBeenCalledExactlyOnceWith({ tunnelName: 't1', expectedURL: fixedURL })
		);
	});

	it('says the assignment could not be loaded instead of showing none', async () => {
		worker.use(
			http.get(tunnelPath, () =>
				HttpResponse.json({ error: 'database unavailable' }, { status: 500 })
			)
		);
		await renderSynced();

		await expect
			.element(page.getByText(/Couldn't load the tunnel assignment: .*database unavailable/))
			.toBeVisible();
		await expect.element(page.getByText('No tunnel assigned.')).not.toBeInTheDocument();
	});

	it("shows an invalid assignment's reason", async () => {
		mockAssignment(assigned('t1', { valid: false, reason: 'tunnel t1 was deleted' }));
		await renderSynced();

		await expect.element(page.getByText('tunnel t1 was deleted')).toBeVisible();
	});

	it('read-only administrators see the assignment but cannot change it', async () => {
		profile.initialize(createMockProfile([Group.ADMIN_READONLY, Group.USER]));
		mockAssignment(assigned());
		await renderSynced();

		await expect.element(picker()).toHaveTextContent('Tunnel One');
		await expect.element(picker()).toHaveAttribute('tabindex', '-1');
		await expect
			.element(page.getByRole('button', { name: 'Remove tunnel' }))
			.not.toBeInTheDocument();
	});

	it('a synced hostname entry shows its saved tunnel and can remove it, but cannot set one', async () => {
		const { get, del } = mockAssignment(
			// GET reports the entry's fixedURL as currentURL, which a hostname entry doesn't have.
			assigned('t1', {
				currentURL: '',
				valid: false,
				reason: 'tunnel assignments require a literal fixed URL'
			})
		);
		await renderSynced(
			syncedEntry({
				manifest: { entryKey: 'acme', remoteConfig: { hostname: 'acme.example' } }
			})
		);

		expect(get).toHaveBeenCalled();
		await expect.element(picker()).toHaveTextContent('Tunnel One');
		await expect.element(picker()).toHaveAttribute('tabindex', '-1');
		await expect
			.element(page.getByText('tunnel assignments require a literal fixed URL'))
			.toBeVisible();
		await page.getByRole('button', { name: 'Remove tunnel' }).click();
		await page.getByRole('button', { name: 'Remove tunnel' }).last().click();
		await vi.waitFor(() => expect(del).toHaveBeenCalledOnce());
	});

	it('detached synced entries use the normal form picker', async () => {
		const { put } = mockAssignment();
		await renderSynced(
			syncedEntry({
				detached: true,
				manifest: { entryKey: 'acme', remoteConfig: { fixedURL, tunnelName: 't1' } }
			}),
			{ readonly: false, synced: false }
		);

		await expect.element(picker()).toHaveAttribute('tabindex', '0');
		await pickTunnel('Tunnel Two');
		await expect.element(picker()).toHaveTextContent('Tunnel Two');
		expect(put).not.toHaveBeenCalled();
	});
});
