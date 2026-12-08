import { AUTH_PROVIDERS_VIEW_PATH } from '$lib/constants';
import { worker } from '../../tests/mocks/worker';
import RecoverPage from './+page.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const grant = 'eyJhbGciOiJNTC1EU0EtNDQifQ.eyJzdWIiOiJzdXBwb3J0In0.c2lnbmF0dXJl';

// This component test has no initialized SvelteKit router; emulate shallow URL replacement with the
// browser's native implementation.
const { goto } = vi.hoisted(() => ({
	goto: vi.fn(async (url: string | URL) => {
		History.prototype.replaceState.call(window.history, null, '', url);
	})
}));
vi.mock('$app/navigation', () => ({
	goto
}));

// On success the page leaves with window.location.replace, which would tear down the test browser.
// Record and cancel that navigation instead.
let departures: { url: string; navigationType: NavigationType }[] = [];
function recordDeparture(event: NavigateEvent) {
	if (new URL(event.destination.url).pathname === window.location.pathname) return;
	departures.push({ url: event.destination.url, navigationType: event.navigationType });
	event.preventDefault();
}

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
	let hashAtRequest: string | undefined;
	const exchange = vi.fn(async ({ request }: { request: Request }) => {
		hashAtRequest = window.location.hash;
		body = await request.json();
		return respond();
	});
	worker.use(http.post('/api/recovery/exchange', exchange));
	return { exchange, sentBody: () => body, hashAtRequest: () => hashAtRequest };
}

beforeEach(() => {
	departures = [];
	navigation.addEventListener('navigate', recordDeparture);
});

afterEach(() => {
	navigation.removeEventListener('navigate', recordDeparture);
	goto.mockClear();
	setFragment('');
});

describe('support recovery page', () => {
	it('strips the grant from the URL before exchanging it', async () => {
		const { sentBody, hashAtRequest } = mockExchange(() => new HttpResponse(null, { status: 200 }));
		setFragment(`#${grant}`);

		render(RecoverPage);

		// Wait on the body: the spy records the call before its request body has finished parsing.
		await vi.waitFor(() => expect(sentBody()).toEqual({ grant }));
		expect(hashAtRequest()).toBe('');
		expect(window.location.href).not.toContain(grant);
	});

	it('replaces itself with the auth providers view once the grant is exchanged', async () => {
		mockExchange(() => new HttpResponse(null, { status: 200 }));
		setFragment(`#${grant}`);

		render(RecoverPage);

		await vi.waitFor(() => expect(departures).toHaveLength(1));
		expect(departures[0]).toEqual({
			url: new URL(AUTH_PROVIDERS_VIEW_PATH, window.location.origin).href,
			navigationType: 'replace'
		});
	});

	it('reports a refused grant without leaving the page', async () => {
		const { exchange } = mockExchange(
			() => new HttpResponse('invalid or expired recovery link', { status: 403 })
		);
		setFragment(`#${grant}`);

		render(RecoverPage);

		await expect
			.element(page.getByText('This recovery link is invalid, expired, or already used.'))
			.toBeVisible();
		await expect
			.element(page.getByText('Ask Obot support to send a new recovery link.'))
			.toBeVisible();
		expect(exchange).toHaveBeenCalledTimes(1);
		expect(departures).toHaveLength(0);
		expect(window.location.href).not.toContain(grant);
	});

	it('reports an incomplete link without calling the server', async () => {
		const { exchange } = mockExchange(() => new HttpResponse(null, { status: 200 }));

		render(RecoverPage);

		await expect.element(page.getByText('This recovery link is incomplete.')).toBeVisible();
		expect(exchange).not.toHaveBeenCalled();
		expect(departures).toHaveLength(0);
	});
});
