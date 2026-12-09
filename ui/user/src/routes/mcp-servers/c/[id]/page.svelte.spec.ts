import { Group } from '$lib/services';
import { createMCPCatalogEntry } from '../../../../tests/helpers/mcp';
import { createMockProfile, preparePageData } from '../../../../tests/helpers/pageData';
import type { PageData } from './$types';
import CatalogEntryPage from './+page.svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

vi.mock('$app/state', async (importOriginal) => {
	const actual = await importOriginal<typeof import('$app/state')>();
	const { createAppState } = await import('../../../../tests/helpers/navigation.svelte');
	return createAppState(actual);
});

vi.mock('$app/navigation', async () => {
	const { applyTestGoto } = await import('../../../../tests/helpers/navigation.svelte');
	return {
		goto: (url: string | URL) => applyTestGoto(url),
		invalidate: vi.fn(),
		invalidateAll: vi.fn(),
		preloadCode: vi.fn(),
		preloadData: vi.fn(),
		beforeNavigate: vi.fn(),
		afterNavigate: vi.fn(),
		onNavigate: vi.fn(),
		pushState: vi.fn(),
		replaceState: vi.fn(),
		disableScrollHandling: vi.fn()
	};
});

const ENTRY_ID = 'default-search-abcde';

async function renderEntryPage({
	groups = [Group.ADMIN],
	powerUserWorkspaceID,
	detached
}: {
	groups?: string[];
	powerUserWorkspaceID?: string;
	detached?: boolean;
} = {}) {
	const catalogEntry = createMCPCatalogEntry({
		id: ENTRY_ID,
		name: 'Search',
		powerUserWorkspaceID,
		detached
	});
	const data = await preparePageData<PageData>({
		profile: createMockProfile(groups),
		catalogEntry
	});
	return render(CatalogEntryPage, { data });
}

const copyButton = () => page.getByRole('button', { name: 'Copy GitOps reference (obot::<id>)' });

describe('catalog entry GitOps reference', () => {
	it('lets an admin copy the reference of a catalog entry', async () => {
		await renderEntryPage();

		await expect
			.element(page.getByRole('heading', { name: 'Search', level: 1 }).last())
			.toBeVisible();
		await expect.element(copyButton()).toBeVisible();
	});

	it.each([
		{
			name: 'a basic user',
			groups: [Group.USER]
		},
		{
			name: 'a Power User workspace entry',
			powerUserWorkspaceID: 'workspace'
		},
		{
			name: 'a detached entry',
			detached: true
		}
	])('hides the reference for $name', async ({ groups, powerUserWorkspaceID, detached }) => {
		await renderEntryPage({ groups, powerUserWorkspaceID, detached });

		await expect
			.element(page.getByRole('heading', { name: 'Search', level: 1 }).last())
			.toBeVisible();
		await expect.element(copyButton()).not.toBeInTheDocument();
	});
});
