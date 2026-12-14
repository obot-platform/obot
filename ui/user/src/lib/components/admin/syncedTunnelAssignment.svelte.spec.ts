import { createMCPCatalogEntry } from '../../../tests/helpers/mcp';
import { worker } from '../../../tests/mocks/worker';
import { SyncedTunnelAssignment, isSyncedTunnelEligible } from './syncedTunnelAssignment.svelte';
import { http, HttpResponse } from 'msw';
import { describe, expect, it, vi } from 'vitest';

const sourceURL = 'https://github.com/acme/catalog';
const fixedURL = 'https://internal.acme/mcp';
const tunnelPath = '/api/mcp-catalogs/default/entries/by-key/acme/tunnel';

function syncedEntry(overrides: Parameters<typeof createMCPCatalogEntry>[0] | object = {}) {
	return createMCPCatalogEntry({
		id: 'acme-entry',
		name: 'Acme',
		runtime: 'remote',
		sourceURL,
		manifest: { entryKey: 'acme', remoteConfig: { fixedURL } },
		...overrides
	});
}

describe('isSyncedTunnelEligible', () => {
	const hostnameEntry = () =>
		syncedEntry({ manifest: { entryKey: 'acme', remoteConfig: { hostname: 'acme.example' } } });
	const envRefEntry = () =>
		syncedEntry({
			manifest: { entryKey: 'acme', remoteConfig: { fixedURL: 'https://${API_HOST}/mcp' } }
		});

	it('accepts any attached synced remote entry, whose saved assignment can be read and removed', () => {
		expect(isSyncedTunnelEligible(syncedEntry())).toBe(true);
		expect(isSyncedTunnelEligible(hostnameEntry())).toBe(true);
		expect(isSyncedTunnelEligible(envRefEntry())).toBe(true);
	});

	it('rejects detached and non-synced entries', () => {
		expect(isSyncedTunnelEligible(syncedEntry({ detached: true }))).toBe(false);
		expect(isSyncedTunnelEligible(syncedEntry({ sourceURL: undefined }))).toBe(false);
	});

	it('only lets a literal fixed URL be assigned a tunnel', () => {
		expect(new SyncedTunnelAssignment('default', syncedEntry()).settable).toBe(true);
		expect(new SyncedTunnelAssignment('default', hostnameEntry()).settable).toBe(false);
		expect(new SyncedTunnelAssignment('default', envRefEntry()).settable).toBe(false);
	});
});

describe('SyncedTunnelAssignment', () => {
	it('treats a 404 as no assignment', async () => {
		worker.use(http.get(tunnelPath, () => HttpResponse.json({}, { status: 404 })));
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(state.assignment).toBeUndefined();
		expect(state.loading).toBe(false);
	});

	it('records a forbidden read', async () => {
		worker.use(http.get(tunnelPath, () => HttpResponse.json({}, { status: 403 })));
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(state.forbidden).toBe(true);
	});

	it('reports a changed Git URL', async () => {
		worker.use(
			http.get(tunnelPath, () =>
				HttpResponse.json({
					tunnelName: 't1',
					expectedURL: 'https://old/mcp',
					currentURL: fixedURL,
					valid: false,
					reason: 'expectedURL must match the current Git catalog entry fixedURL'
				})
			)
		);
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(state.urlChanged).toBe(true);
	});

	it('assigns a tunnel at the current fixed URL', async () => {
		const put = vi.fn();
		let saved: object | undefined;
		worker.use(
			http.get(tunnelPath, () =>
				saved ? HttpResponse.json(saved) : HttpResponse.json({}, { status: 404 })
			),
			http.put(tunnelPath, async ({ request }) => {
				const body = (await request.json()) as object;
				put(new URL(request.url).search, body);
				saved = { ...body, currentURL: fixedURL, valid: true };
				return HttpResponse.json(saved);
			})
		);
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(await state.set('t1')).toBe(true);
		expect(put).toHaveBeenCalledWith(`?sourceURL=${encodeURIComponent(sourceURL)}`, {
			tunnelName: 't1',
			expectedURL: fixedURL
		});
		expect(state.assignment?.tunnelName).toBe('t1');
	});

	it('keeps the assignment and reports the reason when a PUT is rejected', async () => {
		worker.use(
			http.get(tunnelPath, () => HttpResponse.json({}, { status: 404 })),
			http.put(tunnelPath, () =>
				HttpResponse.json(
					{ error: 'invalid tunnel assignment: tunnel t1 does not allow this URL' },
					{ status: 400 }
				)
			)
		);
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(await state.set('t1')).toBe(false);
		expect(state.error).toContain('does not allow');
		expect(state.assignment).toBeUndefined();
	});

	it('clears the assignment', async () => {
		let assigned = true;
		worker.use(
			http.get(tunnelPath, () =>
				assigned
					? HttpResponse.json({
							tunnelName: 't1',
							expectedURL: fixedURL,
							currentURL: fixedURL,
							valid: true
						})
					: HttpResponse.json({}, { status: 404 })
			),
			http.delete(tunnelPath, () => {
				assigned = false;
				return new HttpResponse(null, { status: 204 });
			})
		);
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(state.assignment?.tunnelName).toBe('t1');
		expect(await state.clear()).toBe(true);
		expect(state.assignment).toBeUndefined();
	});

	it('keeps a saved assignment when the reload after saving fails', async () => {
		let saved = false;
		worker.use(
			http.get(tunnelPath, () =>
				saved
					? HttpResponse.json({ error: 'database unavailable' }, { status: 500 })
					: HttpResponse.json({}, { status: 404 })
			),
			http.put(tunnelPath, () => {
				saved = true;
				return HttpResponse.json({
					tunnelName: 't1',
					expectedURL: fixedURL,
					currentURL: fixedURL,
					valid: true
				});
			})
		);
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(await state.set('t1')).toBe(true);
		expect(state.assignment?.tunnelName).toBe('t1');
		expect(state.loadError).toContain('database unavailable');
	});

	it('reports a failed read instead of treating it as no assignment', async () => {
		worker.use(
			http.get(tunnelPath, () =>
				HttpResponse.json({ error: 'database unavailable' }, { status: 500 })
			)
		);
		const state = new SyncedTunnelAssignment('default', syncedEntry());
		await state.load();
		expect(state.assignment).toBeUndefined();
		expect(state.loadError).toContain('database unavailable');
	});
});
