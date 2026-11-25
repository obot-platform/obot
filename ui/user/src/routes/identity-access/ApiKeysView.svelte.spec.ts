import { page as appPage } from '$app/state';
import { Group } from '$lib/services';
import type { APIKey } from '$lib/services/api-keys/types';
import { notifications } from '$lib/stores';
import { goto } from '$lib/url';
import { applyTestGoto } from '../../tests/helpers/navigation.svelte';
import { createMockProfile, preparePageData } from '../../tests/helpers/pageData';
import { getProfileResponse, listUsersResponse } from '../../tests/mocks/data';
import { worker } from '../../tests/mocks/worker';
import ApiKeysView from './ApiKeysView.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

vi.mock('$app/state', async (importOriginal) => {
	const actual = await importOriginal<typeof import('$app/state')>();
	const { createAppState } = await import('../../tests/helpers/navigation.svelte');
	return createAppState(actual);
});

vi.mock(import('$lib/url'), async (importOriginal) => {
	const actual = await importOriginal();
	const { applyTestGoto } = await import('../../tests/helpers/navigation.svelte');
	return {
		...actual,
		goto: vi.fn((url: Parameters<typeof actual.goto>[0]) => applyTestGoto(String(url)))
	};
});

const apiKey: APIKey = {
	id: 42,
	userId: Number(listUsersResponse[0].id),
	name: 'Test Agent Scope',
	description: 'Test scope',
	canAccessAPI: false,
	canAccessLLMProxy: true,
	canAccessSkills: false,
	canAccessDeviceScans: false,
	createdAt: '2026-01-01T00:00:00.000Z'
};

const apiKeyPrefix = `ok1-${apiKey.userId}-${apiKey.id}-*****`;

async function renderApiKeysView({
	isAdmin,
	readonly = false,
	profileId,
	groups
}: {
	isAdmin: boolean;
	readonly?: boolean;
	profileId?: string;
	groups?: string[];
}) {
	const profile = createMockProfile(groups ?? (readonly ? [Group.AUDITOR] : [Group.ADMIN]));
	if (profileId) profile.id = profileId;
	await preparePageData({ profile });

	return render(ApiKeysView, {
		apiKeys: [apiKey],
		users: isAdmin ? listUsersResponse : [],
		isAdmin
	});
}

async function openRowActions() {
	const row = page.getByRole('row').filter({ hasText: apiKey.name });
	await row.getByRole('button', { name: 'Row actions' }).click();
}

function resetCreateQuery() {
	const next = new URL(appPage.url.href);
	next.searchParams.delete('new');
	applyTestGoto(next);
}

beforeEach(() => {
	vi.mocked(goto).mockImplementation((url) => applyTestGoto(String(url)));
	resetCreateQuery();
});

afterEach(() => {
	vi.restoreAllMocks();
	resetCreateQuery();
});

async function openCreateForm() {
	const next = new URL(appPage.url.href);
	next.searchParams.set('new', 'true');
	applyTestGoto(next);
	await renderApiKeysView({ isAdmin: true });
	await expect.element(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
}

describe('ApiKeysView', () => {
	it('shows user table without admin-only creator column', async () => {
		await renderApiKeysView({ isAdmin: false });

		await expect.element(page.getByText(apiKey.name, { exact: true })).toBeVisible();
		await expect.element(page.getByText('Created By', { exact: true })).not.toBeInTheDocument();
	});

	it('shows admin creator column', async () => {
		await renderApiKeysView({ isAdmin: true });

		await expect.element(page.getByText('Created By', { exact: true }).first()).toBeVisible();
	});

	it('hides mutations for readonly admin', async () => {
		await renderApiKeysView({ isAdmin: true, readonly: true, profileId: 'auditor-1' });

		await openRowActions();
		await expect.element(page.getByText('View Related Logs', { exact: true })).toBeVisible();
		await expect
			.element(page.getByRole('link', { name: apiKeyPrefix, exact: true }))
			.toHaveAttribute(
				'href',
				`/identity-access/api-keys/${apiKey.id}/${encodeURIComponent(apiKeyPrefix)}`
			);
		await expect
			.element(page.getByRole('button', { name: 'Delete', exact: true }))
			.not.toBeInTheDocument();
	});

	it('shows related log link and delete in the row menu for admins', async () => {
		await renderApiKeysView({ isAdmin: true });

		await openRowActions();
		await expect.element(page.getByText('View Related Logs', { exact: true })).toBeVisible();
		await expect
			.element(page.getByRole('link', { name: apiKeyPrefix, exact: true }))
			.toHaveAttribute(
				'href',
				`/identity-access/api-keys/${apiKey.id}/${encodeURIComponent(apiKeyPrefix)}`
			);
		await expect.element(page.getByRole('button', { name: 'Delete', exact: true })).toBeVisible();
	});

	it('shows delete but not related logs in the row menu for non-admin owners', async () => {
		await renderApiKeysView({ isAdmin: false, groups: [Group.USER] });

		await openRowActions();
		await expect
			.element(page.getByText('View Related Logs', { exact: true }))
			.not.toBeInTheDocument();
		await expect
			.element(page.getByRole('link', { name: apiKeyPrefix, exact: true }))
			.not.toBeInTheDocument();
		await expect.element(page.getByRole('button', { name: 'Delete', exact: true })).toBeVisible();
	});

	it('keeps Save enabled and flags the name and server choice before creating', async () => {
		await openCreateForm();

		const save = page.getByRole('button', { name: 'Save', exact: true });
		await expect.element(save).toBeEnabled();
		await save.click();

		const name = page.getByRole('textbox', { name: 'Name', exact: true });
		await expect.element(name).toHaveAttribute('aria-invalid', 'true');
		await expect.element(name).toHaveFocus();
		await expect.element(page.getByText('Name is required.', { exact: true })).toBeVisible();
		await expect
			.element(page.getByText('Select at least one server or enable a capability'))
			.toBeVisible();
		expect(goto).not.toHaveBeenCalled();
	});

	it('stores the one-time key and replaces the URL with the detail route after save', async () => {
		const notified = vi.spyOn(notifications, 'add');
		const submitted = vi.fn();
		worker.use(
			http.post('/api/api-keys', async ({ request }) => {
				submitted(await request.json());
				return HttpResponse.json({
					id: 99,
					userId: Number(getProfileResponse.id),
					name: 'Mail key',
					key: 'ok1-one-time-secret',
					canAccessAPI: false,
					canAccessLLMProxy: false,
					canAccessSkills: false,
					canAccessDeviceScans: false,
					mcpServerIds: ['*'],
					createdAt: '2026-01-01T00:00:00.000Z'
				});
			})
		);
		await openCreateForm();

		await page.getByRole('textbox', { name: 'Name', exact: true }).fill('Mail key');
		await page.getByRole('button', { name: /All MCP Servers/ }).click();
		await page.getByRole('button', { name: 'Save', exact: true }).click();

		const dialog = page.getByRole('dialog', { name: 'API Key Created' });
		await expect.element(dialog.getByLabelText('Your API Key')).toHaveValue('ok1-one-time-secret');
		expect(goto).not.toHaveBeenCalledWith('/identity-access/api-keys/99', expect.anything());

		await dialog.getByRole('button', { name: "I've saved my key" }).click();
		await vi.waitFor(() =>
			expect(goto).toHaveBeenCalledWith('/identity-access/api-keys/99', { replaceState: true })
		);
		expect(submitted).toHaveBeenCalledWith(
			expect.objectContaining({ name: 'Mail key', mcpServerIds: ['*'] })
		);
		expect(notified).toHaveBeenCalledWith('Mail key created.', 'success');
		await expect.element(page.getByText('Mail key', { exact: true })).toBeVisible();
	});

	it('cancels creation and returns to the list', async () => {
		await openCreateForm();

		await page.getByRole('button', { name: 'Cancel', exact: true }).click();

		await vi.waitFor(() => expect(goto).toHaveBeenCalled());
		const [target, options] = vi.mocked(goto).mock.calls.at(-1)!;
		expect(options).toEqual({ replaceState: true });
		expect(new URL(String(target), appPage.url.origin).searchParams.has('new')).toBe(false);
		await expect
			.element(page.getByRole('button', { name: 'Save', exact: true }))
			.not.toBeInTheDocument();
		await expect.element(page.getByText(apiKey.name, { exact: true })).toBeVisible();
	});
});
