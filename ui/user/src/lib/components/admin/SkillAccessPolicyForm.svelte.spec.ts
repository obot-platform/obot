import { Group, type SkillAccessPolicy } from '$lib/services';
import { goto } from '$lib/url';
import { createMockProfile, preparePageData } from '../../../tests/helpers/pageData';
import { worker } from '../../../tests/mocks/worker';
import SkillAccessPolicyForm from './SkillAccessPolicyForm.svelte';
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

const draft = {
	displayName: 'Analysts',
	subjects: [{ type: 'selector', id: '*' }],
	resources: [{ type: 'selector', id: '*' }]
} as SkillAccessPolicy;

const savedPolicy: SkillAccessPolicy = {
	...draft,
	id: 'sap1',
	created: '2026-01-01T00:00:00Z',
	displayName: 'Analysts'
};

beforeEach(() => {
	worker.use(
		http.get('/api/skills', () => HttpResponse.json({ items: [] })),
		http.get('/api/skill-repositories', () => HttpResponse.json({ items: [] }))
	);
});

async function renderForm(
	props: {
		skillAccessPolicy?: SkillAccessPolicy;
		onCreate?: (policy: SkillAccessPolicy) => void;
		onUpdate?: (policy: SkillAccessPolicy) => void;
		readonly?: boolean;
	} = {}
) {
	render(SkillAccessPolicyForm, props);
	const skillsReady = props.skillAccessPolicy?.resources?.length
		? page.getByText('All Skills')
		: page.getByText('No skills added.');
	await expect.element(skillsReady).toBeVisible();
	if (props.skillAccessPolicy?.subjects?.length) {
		await expect.element(page.getByText('All Obot Users')).toBeVisible();
	}
}

describe('SkillAccessPolicyForm', () => {
	it('keeps Save enabled and flags name, users, and skills before saving', async () => {
		const created = vi.fn();
		worker.use(
			http.post('/api/skill-access-rules', () => {
				created();
				return HttpResponse.json(savedPolicy);
			})
		);
		await renderForm();
		await expect
			.element(
				page.getByText('The users, groups and agents this policy grants skill access to.').first()
			)
			.toBeVisible();
		await expect
			.element(page.getByText('The skills these users, groups and agents can use.').first())
			.toBeVisible();

		const save = page.getByRole('button', { name: 'Save', exact: true });
		await expect.element(save).toBeEnabled();
		await save.click();

		const name = page.getByRole('textbox', { name: 'Name', exact: true });
		await expect.element(name).toHaveAttribute('aria-invalid', 'true');
		await expect.element(name).toHaveFocus();
		await expect.element(page.getByText('Name is required.')).toBeVisible();
		await expect.element(page.getByText('Add at least one user, group or agent.')).toBeVisible();
		await expect.element(page.getByText('Add at least one skill.')).toBeVisible();
		expect(created).not.toHaveBeenCalled();

		await name.fill('Analysts');
		await expect.element(page.getByText('Name is required.')).not.toBeInTheDocument();
		await expect.element(page.getByText('Add at least one user, group or agent.')).toBeVisible();
		await expect.element(page.getByText('Add at least one skill.')).toBeVisible();
		await save.click();
		expect(created).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
	});

	it('creates a policy once name, users, and skills are set', async () => {
		const onCreate = vi.fn();
		let body: unknown;
		worker.use(
			http.post('/api/skill-access-rules', async ({ request }) => {
				body = await request.json();
				return HttpResponse.json({ ...(body as SkillAccessPolicy), ...savedPolicy });
			})
		);
		await renderForm({ skillAccessPolicy: draft, onCreate });

		await page.getByRole('button', { name: 'Save', exact: true }).click();

		await vi.waitFor(() => expect(onCreate).toHaveBeenCalled());
		expect(body).toMatchObject({
			displayName: 'Analysts',
			subjects: [{ type: 'selector', id: '*' }],
			resources: [{ type: 'selector', id: '*' }]
		});
		expect(goto).not.toHaveBeenCalled();
	});

	it('cancels to the skill access policy list', async () => {
		await renderForm();

		await page.getByRole('button', { name: 'Cancel', exact: true }).click();

		expect(goto).toHaveBeenCalledWith('/skills?view=access-policies');
	});

	it('updates an existing policy without leaving the page', async () => {
		const onUpdate = vi.fn();
		let body: unknown;
		worker.use(
			http.put('/api/skill-access-rules/sap1', async ({ request }) => {
				body = await request.json();
				return HttpResponse.json({ ...savedPolicy, ...(body as SkillAccessPolicy) });
			})
		);
		await renderForm({ skillAccessPolicy: savedPolicy, onUpdate });

		const name = page.getByRole('textbox', { name: 'Name', exact: true });
		await expect.element(page.getByRole('heading', { name: 'Analysts' })).toBeVisible();
		await name.fill('Reviewers');
		await expect.element(page.getByRole('heading', { name: 'Analysts' })).toBeVisible();
		await page.getByRole('button', { name: 'Update', exact: true }).click();

		await vi.waitFor(() => expect(onUpdate).toHaveBeenCalled());
		expect(body).toMatchObject({ displayName: 'Reviewers' });
		await expect.element(page.getByRole('heading', { name: 'Reviewers' })).toBeVisible();
		await expect.element(name).toBeVisible();
		expect(goto).not.toHaveBeenCalled();
	});

	it('keeps the saved name when the name field is cleared', async () => {
		const onUpdate = vi.fn();
		await renderForm({ skillAccessPolicy: savedPolicy, onUpdate });

		await page.getByRole('textbox', { name: 'Name', exact: true }).fill('');
		await expect.element(page.getByRole('heading', { name: 'Analysts' })).toBeVisible();
		await page.getByRole('button', { name: 'Update', exact: true }).click();

		await expect.element(page.getByText('Name is required.')).toBeVisible();
		expect(onUpdate).not.toHaveBeenCalled();
	});

	it('hides Save and Cancel when the policy is read-only', async () => {
		await renderForm({ readonly: true });

		await expect
			.element(page.getByRole('button', { name: 'Save', exact: true }))
			.not.toBeInTheDocument();
		await expect
			.element(page.getByRole('button', { name: 'Cancel', exact: true }))
			.not.toBeInTheDocument();
	});
});

// A rule that is not saved yet (it has no ID) and already has its name and resources, so that only the
// subjects remain to be chosen.
const agentDraft = {
	displayName: 'Skills for bots',
	subjects: [],
	resources: [{ type: 'selector', id: '*' }]
} as unknown as SkillAccessPolicy;

function mockApis() {
	const created = vi.fn();
	worker.use(
		http.get('/api/agents', () =>
			HttpResponse.json({
				items: [
					{ id: '5', displayName: 'Build bot', status: 'active', activeAPIKeyCount: 1 },
					{ id: '9', displayName: 'Retired bot', status: 'deleted', activeAPIKeyCount: 0 }
				]
			})
		),
		http.post('/api/skill-access-rules', async ({ request }) => {
			const body = (await request.json()) as Record<string, unknown>;
			created(body);
			return HttpResponse.json({ ...body, id: 'sar1', created: '2026-01-01T00:00:00Z' });
		})
	);
	return created;
}

async function openPicker() {
	await page.getByRole('button', { name: 'Add User/Group' }).click();
	await expect.element(page.getByRole('button', { name: /Build bot/ })).toBeVisible();
}

describe('SkillAccessPolicyForm: agent subjects', () => {
	it('saves a selected agent as an agent subject', async () => {
		const created = mockApis();
		render(SkillAccessPolicyForm, { skillAccessPolicy: { ...agentDraft } });

		await openPicker();
		await page.getByRole('button', { name: /Build bot/ }).click();
		await page.getByRole('button', { name: 'Confirm' }).click();
		await page.getByRole('button', { name: 'Save', exact: true }).click();

		await vi.waitFor(() => expect(created).toHaveBeenCalled());
		expect(created.mock.calls[0][0]).toMatchObject({ subjects: [{ type: 'agent', id: '5' }] });
	});

	it('saves All Obot Users as the selector wildcard, with an agent next to it', async () => {
		const created = mockApis();
		render(SkillAccessPolicyForm, { skillAccessPolicy: { ...agentDraft } });

		await openPicker();
		await page.getByRole('button', { name: /All Obot Users/ }).click();
		// All Obot Users doesn't include agents, so a rule for every user names its agents next to it.
		await expect.element(page.getByRole('button', { name: /Build bot/ })).toBeEnabled();
		await page.getByRole('button', { name: /Build bot/ }).click();
		await page.getByRole('button', { name: 'Confirm' }).click();
		await page.getByRole('button', { name: 'Save', exact: true }).click();

		await vi.waitFor(() => expect(created).toHaveBeenCalled());
		expect(created.mock.calls[0][0].subjects).toEqual(
			expect.arrayContaining([
				{ type: 'selector', id: '*' },
				expect.objectContaining({ type: 'agent' })
			])
		);
	});

	it('shows a deleted agent as such', async () => {
		mockApis();
		render(SkillAccessPolicyForm, {
			skillAccessPolicy: { ...agentDraft, subjects: [{ type: 'agent', id: '9' }] }
		});

		await expect.element(page.getByText('Retired bot (Deleted)')).toBeVisible();
	});
});
