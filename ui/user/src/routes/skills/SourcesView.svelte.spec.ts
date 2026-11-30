import type { SkillRepository } from '$lib/services/admin/types';
import SourcesView from './SourcesView.svelte';
import { expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const source: SkillRepository = {
	id: 'skills-source',
	displayName: 'Internal Skills',
	repoURL: 'https://example.com/skills.git',
	ref: 'main',
	created: '2026-01-01T00:00:00Z',
	isSyncing: false,
	discoveredSkillCount: 3
};

it.each([true, false])(
	'only offers bulk actions on writable skill sources (read-only: %s)',
	async (isAdminReadonly) => {
		render(SourcesView, {
			skillRepositories: [source],
			syncingIds: new Set<string>(),
			isAdminReadonly,
			onEdit: vi.fn(),
			onDelete: vi.fn(),
			onSync: vi.fn(),
			onOpenSyncError: vi.fn(),
			onSelectRepository: vi.fn()
		});

		await expect.element(page.getByRole('link', { name: source.repoURL })).toBeVisible();
		const firstColumn = page.getByCSS('thead:not(.hidden) th').first();
		if (isAdminReadonly) {
			await expect.element(firstColumn).toHaveTextContent('Name');
			await expect
				.element(page.getByRole('row').filter({ hasText: source.displayName }).getByRole('button'))
				.not.toBeInTheDocument();
		} else {
			await firstColumn.getByRole('button').click({ force: true });
			await expect.element(page.getByRole('button', { name: 'Sync', exact: true })).toBeEnabled();
			await expect.element(page.getByRole('button', { name: 'Delete', exact: true })).toBeEnabled();
		}
	}
);
