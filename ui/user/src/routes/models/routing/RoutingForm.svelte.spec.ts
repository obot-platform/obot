import { worker } from '../../../tests/mocks/worker';
import RoutingForm from './RoutingForm.svelte';
import { http, HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const provider = (name: string) => ({
	name,
	network_config: {},
	concurrency_and_buffer_size: { concurrency: 1000, buffer_size: 5000 }
});

beforeEach(() => {
	worker.use(
		http.get('/api/llm-gateway/admin/providers', () =>
			HttpResponse.json({ providers: [provider('openai')], total: 1 })
		)
	);
});

describe('RoutingForm', () => {
	it('keeps a later timeout error when an earlier target is removed', async () => {
		render(RoutingForm, {});

		const form = page.getByRole('form', { name: 'Add Routing Rule' });
		await expect.element(form).toBeVisible();

		await form.getByRole('button', { name: 'Add target' }).click();
		const timeouts = form.getByLabelText('Time to first token timeout');
		await timeouts.nth(1).fill('0');
		await form.getByRole('button', { name: 'Save', exact: true }).click();

		await expect.element(timeouts.nth(0)).not.toHaveAttribute('aria-invalid');
		await expect.element(timeouts.nth(1)).toHaveAttribute('aria-invalid', 'true');

		await form.getByRole('button', { name: 'Remove' }).first().click();

		await expect.element(timeouts.nth(0)).toHaveAttribute('aria-invalid', 'true');
		await expect.element(timeouts.nth(0)).toHaveValue(0);

		await form.getByRole('button', { name: 'Add target' }).click();

		await expect.element(timeouts.nth(0)).toHaveAttribute('aria-invalid', 'true');
		await expect.element(timeouts.nth(1)).not.toHaveAttribute('aria-invalid');
	});
});
