import { userDeviceSettings } from '$lib/stores';
import { formatLogTimestamp } from '$lib/time';
import RecoveryUsedBanner from './RecoveryUsedBanner.svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const grants = [
	{
		id: 'grant-2',
		email: 'contact@example.com',
		actor: 'support@example.com',
		reason: 'Restore access after a broken provider',
		exchangedAt: '2026-12-01T10:00:00Z'
	},
	{
		id: 'grant-1',
		email: 'other@example.com',
		actor: 'another-support@example.com',
		reason: 'An earlier ticket',
		exchangedAt: '2026-11-25T09:30:00Z'
	}
];

describe('RecoveryUsedBanner', () => {
	it('lists each grant when, for whom, by whom, and why', async () => {
		render(RecoveryUsedBanner, { grants, onDismiss: vi.fn() });

		await expect
			.element(page.getByText('Obot support used a recovery link to access this environment.'))
			.toBeVisible();
		await page.getByRole('button', { name: 'View details' }).click();

		const dialog = page.getByRole('dialog');
		for (const grant of grants) {
			const row = dialog.getByRole('row').filter({ hasText: grant.email });
			await expect.element(row.getByText(grant.actor)).toBeVisible();
			await expect.element(row.getByText(grant.reason)).toBeVisible();
			await expect
				.element(
					row.getByText(formatLogTimestamp(grant.exchangedAt, userDeviceSettings.timeFormat))
				)
				.toBeVisible();
		}
	});

	it('can be dismissed', async () => {
		const onDismiss = vi.fn();
		render(RecoveryUsedBanner, { grants, onDismiss });

		await page.getByRole('button', { name: 'Dismiss support recovery notice' }).click();

		expect(onDismiss).toHaveBeenCalledOnce();
	});
});
