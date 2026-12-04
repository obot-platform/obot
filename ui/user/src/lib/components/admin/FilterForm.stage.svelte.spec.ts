import type { MCPFilterInput } from '$lib/services';
import { preparePageData } from '../../../tests/helpers/pageData';
import { worker } from '../../../tests/mocks/worker';
import FilterForm from './FilterForm.svelte';
import { http, HttpResponse } from 'msw';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

function mockCreate() {
	const manifest = vi.fn();
	worker.use(
		http.post('/api/mcp-webhook-validations', async ({ request }) => {
			manifest(await request.json());
			return HttpResponse.json({ id: 'stage-test' });
		}),
		http.post('/api/mcp-webhook-validations/stage-test/launch', () => HttpResponse.json({}))
	);
	return manifest;
}

const authorizationFilter: MCPFilterInput = {
	id: 'authz-filter',
	created: '2026-11-01T00:00:00Z',
	type: 'mcpwebhookvalidation',
	name: 'Policy check',
	stage: 'authorization',
	url: 'https://policy.example/authorize',
	resources: [{ id: 'default', type: 'mcpCatalog' }],
	hasSecret: false,
	configured: true
};

describe('filter stage', () => {
	it('defaults to the content stage', async () => {
		await preparePageData();
		render(FilterForm, {});

		await expect.element(page.getByRole('radio', { name: 'Content', exact: true })).toBeChecked();
		await expect
			.element(page.getByRole('radio', { name: 'Authorization', exact: true }))
			.not.toBeChecked();
		await expect
			.element(page.getByRole('heading', { name: 'Create Filter', exact: true }))
			.toBeVisible();
	});

	it('hides allowed-to-mutate for authorization and submits the stage without it', async () => {
		await preparePageData();
		const manifest = mockCreate();
		const onCreate = vi.fn();
		render(FilterForm, { onCreate });

		// A server-backed content filter offers mutation.
		// The runtime Select has no accessible name; it is the form's first combobox.
		await page.getByRole('combobox').first().click();
		await page.getByRole('button', { name: 'NPX', exact: true }).click();
		await expect.element(page.getByText('Enable Mutable Response')).toBeVisible();

		await page.getByRole('radio', { name: 'Authorization', exact: true }).click();
		await expect.element(page.getByText('Enable Mutable Response')).not.toBeInTheDocument();
		await expect.element(page.getByText(/before any content filter/)).toBeVisible();

		// Back to a webhook URL to keep the submission simple.
		await page.getByRole('combobox').first().click();
		await page.getByRole('button', { name: 'Webhook URL', exact: true }).click();
		await page.getByLabelText('Name', { exact: true }).fill('Policy check');
		await page.getByLabelText('Webhook URL').fill('https://policy.example/authorize');
		await page.getByRole('button', { name: 'Save', exact: true }).click();

		await vi.waitFor(() => expect(onCreate).toHaveBeenCalled());
		const body = manifest.mock.calls[0][0];
		expect(body).toMatchObject({
			name: 'Policy check',
			stage: 'authorization',
			url: 'https://policy.example/authorize'
		});
		expect(body).not.toHaveProperty('allowedToMutate');
	});

	it('shows the stage of an existing authorization filter but does not let it change', async () => {
		await preparePageData();
		const reveal = vi.fn();
		worker.use(
			http.post('/api/mcp-webhook-validations/authz-filter/reveal', () => {
				reveal();
				return HttpResponse.json({}, { status: 404 });
			})
		);
		render(FilterForm, { filter: authorizationFilter });

		const authorization = page.getByRole('radio', { name: 'Authorization', exact: true });
		await expect.element(authorization).toBeChecked();
		await expect.element(authorization).toBeDisabled();
		await expect.element(page.getByRole('radio', { name: 'Content', exact: true })).toBeDisabled();
		await expect
			.element(page.getByText('A filter’s stage can’t be changed after it is created.'))
			.toBeVisible();
		// Settle the saved-value lookup before the handlers reset.
		await vi.waitFor(() => expect(reveal).toHaveBeenCalled());
	});
});
