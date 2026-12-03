import * as navigation from '$lib/navigation';
import { notifications, profile, userDeviceSettings } from '$lib/stores';
import { formatTime } from '$lib/time';
import { createMockProfile } from '../../tests/helpers/pageData';
import { worker } from '../../tests/mocks/worker';
import RecoverySessionBar from './RecoverySessionBar.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

vi.mock(import('$lib/navigation'), { spy: true });

const expiresAt = '2026-12-02T17:00:00Z';

function renderBar() {
	profile.initialize({
		...createMockProfile([]),
		email: 'contact@example.com',
		currentAuthProvider: 'obot-recovery',
		recoverySessionExpiresAt: expiresAt,
		isRecoverySession: () => true
	});
	return render(RecoverySessionBar);
}

afterEach(() => {
	vi.mocked(navigation.navigateTo).mockRestore();
	notifications.items.splice(0);
});

describe('RecoverySessionBar', () => {
	it('shows whose session it is and when it ends', async () => {
		renderBar();

		await expect
			.element(
				page.getByText(
					`Recovery session for contact@example.com, ends at ${formatTime(expiresAt, userDeviceSettings.timeFormat)}`
				)
			)
			.toBeVisible();
	});

	it('finishes recovery and leaves for the start page', async () => {
		vi.mocked(navigation.navigateTo).mockImplementation(() => {});
		const finish = vi.fn(() => new HttpResponse(null, { status: 204 }));
		worker.use(http.post('/api/recovery/finish', finish));
		renderBar();

		await page.getByRole('button', { name: 'Finish recovery' }).click();

		await vi.waitFor(() => expect(finish).toHaveBeenCalledOnce());
		await vi.waitFor(() => expect(navigation.navigateTo).toHaveBeenCalledWith('/'));
	});

	it('reports a failure to finish and stays usable', async () => {
		vi.mocked(navigation.navigateTo).mockImplementation(() => {});
		worker.use(http.post('/api/recovery/finish', () => new HttpResponse('boom', { status: 500 })));
		renderBar();

		const finish = page.getByRole('button', { name: 'Finish recovery' });
		await finish.click();

		await vi.waitFor(() =>
			expect(notifications.items.some((item) => item.kind === 'error')).toBe(true)
		);
		await expect.element(finish).toBeEnabled();
		expect(navigation.navigateTo).not.toHaveBeenCalled();
	});
});
