import { page as appPage } from '$app/state';
import { Group, Role } from '$lib/services';
import { createMockProfile, preparePageData } from '../../tests/helpers/pageData';
import { worker } from '../../tests/mocks/worker';
import type { PageData } from './$types';
import { load } from './+page';
import IdentityAccessPage from './+page.svelte';
import { http, HttpResponse } from 'msw';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

async function renderRoles(role: number, groups: string[] = [Group.ADMIN]) {
	const save = vi.fn<(body: unknown) => void>();
	worker.use(
		http.get('/api/user-default-role-settings', () => HttpResponse.json({ role })),
		http.post('/api/user-default-role-settings', async ({ request }) => {
			const body = await request.json();
			save(body);
			return HttpResponse.json(body);
		})
	);

	const profile = createMockProfile(groups);
	const url = appPage.url as URL;
	url.searchParams.set('view', 'roles');
	localStorage.setItem('seenSplashDialog', new Date().toISOString());
	const settings = await load({ fetch, url, parent: async () => ({ profile }) } as Parameters<
		typeof load
	>[0]);
	const data = await preparePageData<PageData>({ ...settings, profile });
	render(IdentityAccessPage, { data });
	return save;
}

const standard = () => page.getByRole('radio', { name: /^Standard User/ });
const readOnlyAdmin = () => page.getByRole('checkbox', { name: /^Read-Only Admin/ });
const auditor = () => page.getByRole('checkbox', { name: /^Auditor/ });
const saveButton = () => page.getByRole('button', { name: 'Save', exact: true });

function clickFooterButton(button: ReturnType<typeof saveButton>) {
	// The sticky footer's buttons do not receive pointer clicks in the test viewport.
	(button.element() as HTMLElement).click();
}

describe('default user role settings', () => {
	it('preserves Read-Only Admin when changing the default base role', async () => {
		const save = await renderRoles(Role.BASIC | Role.ADMIN_READONLY);
		await page.getByRole('radio', { name: /^Power User\b(?! Plus)/ }).click();
		clickFooterButton(saveButton());
		await vi.waitFor(() => expect(save).toHaveBeenCalledTimes(1));
		expect(save).toHaveBeenCalledWith({ role: Role.POWERUSER | Role.ADMIN_READONLY });
		await expect.element(readOnlyAdmin()).toBeChecked();
	});

	it('shows a saved Standard User and Read-Only Admin combination to a read-only viewer', async () => {
		await renderRoles(Role.BASIC | Role.ADMIN_READONLY, [Group.ADMIN_READONLY]);

		await expect.element(standard()).toBeChecked();
		await expect.element(standard()).toBeDisabled();
		await expect.element(readOnlyAdmin()).toBeChecked();
		await expect.element(readOnlyAdmin()).toBeDisabled();
		await expect.element(saveButton()).not.toBeInTheDocument();
	});

	it('supports Owner and Auditor defaults without redundant Read-Only Admin', async () => {
		const save = await renderRoles(Role.ADMIN | Role.AUDITOR, [Group.ADMIN, Group.OWNER]);
		const admin = page.getByRole('radio', { name: /^Admin\b/ });
		const owner = page.getByRole('radio', { name: /^Owner\b/ });

		await expect.element(admin).toBeChecked();
		await expect.element(auditor()).toBeChecked();
		await expect.element(readOnlyAdmin()).toBeDisabled();
		await expect.element(readOnlyAdmin()).toHaveAccessibleName(/already have full admin access/);

		await standard().click();
		await readOnlyAdmin().click();
		await expect.element(readOnlyAdmin()).toBeChecked();
		await owner.click();
		await expect.element(readOnlyAdmin()).toBeDisabled();
		await expect.element(readOnlyAdmin()).not.toBeChecked();
		clickFooterButton(saveButton());
		await vi.waitFor(() => expect(save).toHaveBeenCalledWith({ role: Role.OWNER | Role.AUDITOR }));

		await expect.element(saveButton()).toBeEnabled();
		await standard().click();
		await readOnlyAdmin().click();
		await auditor().click();
		clickFooterButton(page.getByRole('button', { name: 'Reset', exact: true }));
		await expect.element(owner).toBeChecked();
		await expect.element(auditor()).toBeChecked();
		await expect.element(readOnlyAdmin()).not.toBeChecked();
	});

	it('does not let a non-owner overwrite a default containing Auditor', async () => {
		await renderRoles(Role.ADMIN | Role.AUDITOR);

		await expect.element(auditor()).not.toBeInTheDocument();
		await expect.element(standard()).toBeDisabled();
		await expect.element(saveButton()).not.toBeInTheDocument();
		await expect.element(page.getByText(/^Only an Owner can edit this default/)).toBeVisible();
	});

	it('still saves a base-only default for admins', async () => {
		const save = await renderRoles(Role.BASIC);
		await expect.element(standard()).toBeChecked();
		await expect.element(auditor()).not.toBeInTheDocument();
		await expect.element(page.getByRole('radio', { name: /^Owner\b/ })).not.toBeInTheDocument();

		await page.getByRole('radio', { name: /^Admin\b/ }).click();
		await expect.element(readOnlyAdmin()).toBeDisabled();
		clickFooterButton(saveButton());
		await vi.waitFor(() => expect(save).toHaveBeenCalledWith({ role: Role.ADMIN }));
	});
});
