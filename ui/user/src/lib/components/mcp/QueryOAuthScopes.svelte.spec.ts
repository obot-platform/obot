import { reactive } from '../../../tests/helpers/reactive.svelte';
import { worker } from '../../../tests/mocks/worker';
import RemoteRuntimeForm from './RemoteRuntimeForm.svelte';
import { http, HttpResponse } from 'msw';
import { expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

it('queries the entered URL and lets the admin select discovered scopes', async () => {
	const config = reactive({ fixedURL: 'https://gmail.example/mcp', scopes: ['read'] });
	const received = vi.fn();
	worker.use(
		http.post('/api/remote-oauth-scopes', async ({ request }) => {
			received(await request.json());
			return HttpResponse.json({ scopes: ['read', 'send'] });
		})
	);
	await render(RemoteRuntimeForm, { config, canQueryScopes: true });
	await page.getByRole('button', { name: 'Query scopes' }).click();
	await expect.element(page.getByRole('checkbox', { name: 'read', exact: true })).toBeChecked();
	const send = page.getByRole('checkbox', { name: 'send', exact: true });
	await expect.element(send).not.toBeChecked();
	expect(received).toHaveBeenCalledWith({ url: 'https://gmail.example/mcp' });
	await send.click();
	await vi.waitFor(() => expect(config.scopes).toEqual(['read', 'send']));
});

it('preserves the selection when the server advertises no scopes', async () => {
	const config = reactive({ url: 'https://gmail.example/mcp', scopes: ['custom'] });
	worker.use(http.post('/api/remote-oauth-scopes', () => HttpResponse.json({ scopes: [] })));
	await render(RemoteRuntimeForm, { config, variant: 'server', canQueryScopes: true });
	await page.getByRole('button', { name: 'Query scopes' }).click();
	await expect
		.element(page.getByText('The server did not advertise any OAuth scopes.'))
		.toBeVisible();
	await expect.element(page.getByRole('checkbox', { name: 'custom', exact: true })).toBeChecked();
	const rows = page.getByRole('textbox', { name: 'Custom scope' });
	await rows.first().fill('custom new-scope');
	await expect.element(rows.nth(1)).toHaveValue('');
	expect(config.scopes).toEqual(['custom', 'new-scope']);
});

it('clears suggestions when the target changes and keeps custom scopes on a failed query', async () => {
	const config = reactive({ fixedURL: 'https://first.example/mcp', scopes: ['custom'] });
	worker.use(
		http.post('/api/remote-oauth-scopes', async ({ request }) => {
			const { url } = (await request.json()) as { url: string };
			return url === 'https://first.example/mcp'
				? HttpResponse.json({ scopes: ['send'] })
				: HttpResponse.json({ message: 'Discovery failed' }, { status: 400 });
		})
	);
	await render(RemoteRuntimeForm, { config, canQueryScopes: true });
	const query = page.getByRole('button', { name: 'Query scopes' });
	await query.click();
	const send = page.getByRole('checkbox', { name: 'send', exact: true });
	await expect.element(send).toBeVisible();
	config.fixedURL = 'https://second.example/mcp';
	await expect.element(send).not.toBeInTheDocument();
	await query.click();
	await expect.element(page.getByRole('alert')).toBeVisible();
	expect(config.scopes).toEqual(['custom']);
});
