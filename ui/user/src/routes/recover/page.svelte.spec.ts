import * as navigation from '$lib/navigation';
import { worker } from '../../tests/mocks/worker';
import RecoverPage from './+page.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

vi.mock(import('$lib/navigation'), { spy: true });

// No SvelteKit router here; use the native history API.
const { goto } = vi.hoisted(() => ({
	goto: vi.fn(async (url: string | URL) => {
		History.prototype.replaceState.call(window.history, null, '', url);
	})
}));
vi.mock('$app/navigation', () => ({
	goto
}));

const grant = 'eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJjb250YWN0In0.c2lnbmF0dXJl';

function setFragment(fragment: string) {
	History.prototype.replaceState.call(
		window.history,
		null,
		'',
		window.location.pathname + fragment
	);
}

function mockExchange(respond: () => Response) {
	let body: unknown;
	const exchange = vi.fn(async ({ request }: { request: Request }) => {
		body = await request.json();
		return respond();
	});
	worker.use(http.post('/api/recovery/exchange', exchange));
	return { exchange, sentBody: () => body };
}

afterEach(() => {
	setFragment('');
	vi.mocked(navigation.navigateTo).mockRestore();
});

describe('support recovery page', () => {
	it('strips the grant from the address bar and waits for a click before exchanging it', async () => {
		vi.mocked(navigation.navigateTo).mockImplementation(() => {});
		const { exchange, sentBody } = mockExchange(() =>
			HttpResponse.json({ expiresAt: '2026-12-02T17:00:00Z' })
		);
		setFragment(`#${grant}`);

		render(RecoverPage);

		const start = page.getByRole('button', { name: 'Start recovery session' });
		await expect.element(start).toBeVisible();
		expect(window.location.hash).toBe('');
		expect(window.location.href).not.toContain(grant);
		expect(exchange).not.toHaveBeenCalled();

		await start.click();

		await vi.waitFor(() => expect(sentBody()).toEqual({ grant }));
		await vi.waitFor(() =>
			expect(navigation.navigateTo).toHaveBeenCalledWith('/identity-access?view=auth-providers')
		);
	});

	it('shows the server refusal inline', async () => {
		vi.mocked(navigation.navigateTo).mockImplementation(() => {});
		mockExchange(
			() =>
				new HttpResponse('this recovery link is invalid, expired, or already used', {
					status: 403
				})
		);
		setFragment(`#${grant}`);

		render(RecoverPage);
		await page.getByRole('button', { name: 'Start recovery session' }).click();

		await expect
			.element(page.getByText('this recovery link is invalid, expired, or already used'))
			.toBeVisible();
		expect(navigation.navigateTo).not.toHaveBeenCalled();
	});

	it('reports an incomplete link without offering to start', async () => {
		const { exchange } = mockExchange(() => HttpResponse.json({}));

		render(RecoverPage);

		await expect
			.element(page.getByText('This recovery link is incomplete. Ask Obot support for a new one.'))
			.toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Start recovery session' }))
			.not.toBeInTheDocument();
		expect(exchange).not.toHaveBeenCalled();
	});
});
