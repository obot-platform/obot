import McpDetachedNotice from './McpDetachedNotice.svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

describe('McpDetachedNotice', () => {
	it('offers to accept ownership', async () => {
		const onAcceptOwnership = vi.fn(async () => {});
		render(McpDetachedNotice, { detached: true, variant: 'notification', onAcceptOwnership });

		await page.getByRole('button', { name: 'Accept ownership' }).click();
		expect(onAcceptOwnership).toHaveBeenCalledOnce();
	});

	it('explains instead of offering ownership of an entry that requires a tunnel', async () => {
		render(McpDetachedNotice, {
			detached: true,
			variant: 'notification',
			onAcceptOwnership: async () => {},
			tunnelRequired: true
		});

		await expect
			.element(page.getByText(/Ownership can't be accepted while this entry requires a tunnel/))
			.toBeVisible();
		await expect.element(page.getByText(/Accept ownership to manage it/)).not.toBeInTheDocument();
		await expect
			.element(page.getByRole('button', { name: 'Accept ownership' }))
			.not.toBeInTheDocument();
	});
});
