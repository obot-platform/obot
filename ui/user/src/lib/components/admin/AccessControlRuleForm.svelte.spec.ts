import { Group, type AccessControlRule } from '$lib/services';
import { goto } from '$lib/url';
import { createMockProfile, preparePageData } from '../../../tests/helpers/pageData';
import { worker } from '../../../tests/mocks/worker';
import AccessControlRuleForm from './AccessControlRuleForm.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

vi.mock(import('$lib/url'), async (importOriginal) => ({
	...(await importOriginal()),
	goto: vi.fn()
}));

beforeEach(async () => {
	await preparePageData({ profile: createMockProfile([Group.ADMIN]) });
});

afterEach(() => {
	vi.mocked(goto).mockClear();
});

const entries = () => ({ entries: [], servers: [], loading: false });

const savedRule: AccessControlRule = {
	id: 'acr1',
	created: '2026-01-01T00:00:00Z',
	displayName: 'Engineering',
	subjects: [],
	resources: []
};

function renderForm(
	props: {
		accessControlRule?: AccessControlRule;
		onCreate?: (rule: AccessControlRule) => void;
		onUpdate?: (rule: AccessControlRule) => void;
		onCancel?: () => void;
		readonly?: boolean;
	} = {}
) {
	return render(AccessControlRuleForm, { mcpEntriesContextFn: entries, ...props });
}

describe('AccessControlRuleForm', () => {
	it('keeps Save enabled and, on click, flags a missing name without saving', async () => {
		const created = vi.fn();
		worker.use(
			http.post('/api/mcp-catalogs/default/access-control-rules', () => {
				created();
				return HttpResponse.json(savedRule);
			})
		);
		renderForm();
		await expect
			.element(page.getByText('The users and groups this policy grants server access to.').first())
			.toBeVisible();
		await expect
			.element(page.getByText('The MCP servers these users and groups can use.').first())
			.toBeVisible();

		const save = page.getByRole('button', { name: 'Save', exact: true });
		await expect.element(save).toBeEnabled();
		await save.click();

		const name = page.getByRole('textbox', { name: 'Name', exact: true });
		await expect.element(name).toHaveAttribute('aria-invalid', 'true');
		await expect.element(name).toHaveFocus();
		await expect.element(page.getByText('Name is required.')).toBeVisible();
		expect(created).not.toHaveBeenCalled();

		await name.fill('   ');
		await expect.element(page.getByText('Name is required.')).toBeVisible();
		await save.click();
		expect(created).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
	});

	it('creates a named rule and stays on the form', async () => {
		const onCreate = vi.fn();
		let body: unknown;
		worker.use(
			http.post('/api/mcp-catalogs/default/access-control-rules', async ({ request }) => {
				body = await request.json();
				return HttpResponse.json({ ...(body as AccessControlRule), ...savedRule });
			})
		);
		renderForm({ onCreate });

		const name = page.getByRole('textbox', { name: 'Name', exact: true });
		await name.fill('Engineering');
		await expect
			.element(page.getByRole('heading', { name: 'Engineering' }))
			.not.toBeInTheDocument();
		await page.getByRole('button', { name: 'Save', exact: true }).click();

		await vi.waitFor(() => expect(onCreate).toHaveBeenCalled());
		expect(body).toMatchObject({ displayName: 'Engineering' });
		await expect.element(page.getByRole('heading', { name: 'Engineering' })).toBeVisible();
		await expect.element(name).toBeVisible();
		expect(onCreate).toHaveBeenCalledWith(expect.objectContaining({ id: 'acr1' }));
		expect(goto).not.toHaveBeenCalled();
	});

	it('cancels to the access policy list', async () => {
		renderForm();

		await page.getByRole('button', { name: 'Cancel', exact: true }).click();

		expect(goto).toHaveBeenCalledWith('/mcp-servers?view=access-policies');
	});

	it('cancels through onCancel when the parent owns navigation', async () => {
		const onCancel = vi.fn();
		renderForm({ onCancel });

		await page.getByRole('button', { name: 'Cancel', exact: true }).click();

		expect(onCancel).toHaveBeenCalledOnce();
		expect(goto).not.toHaveBeenCalled();
	});

	it('updates an existing rule without leaving the page', async () => {
		const onUpdate = vi.fn();
		let body: unknown;
		worker.use(
			http.put('/api/mcp-catalogs/default/access-control-rules/acr1', async ({ request }) => {
				body = await request.json();
				return HttpResponse.json({ ...savedRule, ...(body as AccessControlRule) });
			})
		);
		renderForm({ accessControlRule: savedRule, onUpdate });

		const name = page.getByRole('textbox', { name: 'Name', exact: true });
		await expect.element(page.getByRole('heading', { name: 'Engineering' })).toBeVisible();
		await name.fill('Platform');
		await expect.element(page.getByRole('heading', { name: 'Engineering' })).toBeVisible();
		await page.getByRole('button', { name: 'Update', exact: true }).click();

		await vi.waitFor(() => expect(onUpdate).toHaveBeenCalled());
		expect(body).toMatchObject({ id: 'acr1', displayName: 'Platform' });
		await expect.element(page.getByRole('heading', { name: 'Platform' })).toBeVisible();
		expect(goto).not.toHaveBeenCalled();
	});

	it('keeps the saved name when the name field is cleared', async () => {
		const onUpdate = vi.fn();
		renderForm({ accessControlRule: savedRule, onUpdate });

		await page.getByRole('textbox', { name: 'Name', exact: true }).fill('   ');
		await expect.element(page.getByRole('heading', { name: 'Engineering' })).toBeVisible();
		await page.getByRole('button', { name: 'Update', exact: true }).click();

		await expect.element(page.getByText('Name is required.')).toBeVisible();
		expect(onUpdate).not.toHaveBeenCalled();
	});

	it('hides Save and Cancel when the rule is read-only', async () => {
		renderForm({ readonly: true });

		await expect
			.element(page.getByRole('button', { name: 'Save', exact: true }))
			.not.toBeInTheDocument();
		await expect
			.element(page.getByRole('button', { name: 'Cancel', exact: true }))
			.not.toBeInTheDocument();
	});

	// Access control rules reject agent subjects, so their picker is the plain one.
	it('never offers agents, and offers the wildcard as All Obot Users', async () => {
		worker.use(
			http.get('*/api/agents', () =>
				HttpResponse.json({
					items: [{ id: '5', displayName: 'Build bot', status: 'active', activeAPIKeyCount: 1 }]
				})
			),
			http.get('*/api/users', () =>
				HttpResponse.json({ items: [{ id: '7', displayName: 'Alice', status: 'active' }] })
			)
		);
		renderForm();

		await page.getByRole('button', { name: 'Add User/Group' }).click();
		await expect.element(page.getByText('Alice')).toBeVisible();

		await expect.element(page.getByText('Build bot')).not.toBeInTheDocument();
		await expect.element(page.getByRole('button', { name: /All Agents/ })).not.toBeInTheDocument();
		await expect.element(page.getByRole('button', { name: /All Users/ })).not.toBeInTheDocument();
		await expect.element(page.getByRole('button', { name: /All Obot Users/ })).toBeVisible();
		await expect.element(page.getByRole('button', { name: /and Agents/ })).not.toBeInTheDocument();
	});
});
