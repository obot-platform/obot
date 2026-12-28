import type { MCPFilterInput } from '$lib/services';
import { version } from '$lib/stores';
import { preparePageData } from '../../../tests/helpers/pageData';
import { getVersionResponse } from '../../../tests/mocks/data';
import { worker } from '../../../tests/mocks/worker';
import FilterForm from './FilterForm.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

describe('custom filter in remote-only mode', () => {
	afterEach(() => {
		version.current = getVersionResponse;
	});

	it('starts as a remote filter and offers no hosted types', async () => {
		await preparePageData({ version: { ...getVersionResponse, engine: 'none' } });
		render(FilterForm, {});

		// The Select has no accessible name: its label is not linked to the combobox element.
		const type = page.getByCSS('#filter-runtime-selector');
		await expect.element(type).toHaveTextContent('Remote');
		await type.click();
		const options = page.getByCSS('#filter-runtime-selector-popover');
		await expect.element(options.getByText('Remote', { exact: true })).toBeVisible();
		for (const hosted of ['Webhook URL', 'NPX', 'UVX', 'Containerized']) {
			await expect.element(options.getByText(hosted, { exact: true })).not.toBeInTheDocument();
		}
	});

	it('keeps an existing webhook URL filter as it is', async () => {
		await preparePageData({ version: { ...getVersionResponse, engine: 'none' } });
		const revealed = vi.fn();
		worker.use(
			http.post('/api/mcp-webhook-validations/webhook-filter/reveal', () => {
				revealed();
				return HttpResponse.json({});
			})
		);
		render(FilterForm, {
			filter: {
				id: 'webhook-filter',
				name: 'Webhook',
				url: 'https://hooks.example.com/filter',
				selectors: [],
				resources: [],
				toolName: '',
				allowedToMutate: false,
				created: '2026-12-01T00:00:00Z',
				type: 'mcpwebhookvalidation',
				hasSecret: false,
				configured: true
			} satisfies MCPFilterInput
		});

		const type = page.getByCSS('#filter-runtime-selector');
		await expect.element(type).toHaveTextContent('Webhook URL');
		await expect
			.element(page.getByRole('textbox', { name: /URL/ }).first())
			.toHaveValue('https://hooks.example.com/filter');
		// The form reveals the saved secret on mount; wait for it so it does not outlive the test's handlers.
		await vi.waitFor(() => expect(revealed).toHaveBeenCalled());
	});
});
