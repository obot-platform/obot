import Form from '../Form.svelte';
import { defineForm, numberField } from '../defineForm';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

type Draft = { count: number | null };

const layout = defineForm<Draft>([
	numberField('count', {
		label: () => 'Count',
		required: true,
		min: 1,
		validate: (value) => (value !== null && value < 1 ? 'Count must be at least 1.' : undefined)
	})
]);

async function renderForm(props: { saving?: boolean; count?: number | null } = {}) {
	const data = $state<Draft>({ count: props.count ?? null });
	const onSave = vi.fn();
	await render(Form<Draft>, { data, layout, onSave, saving: props.saving, saveLabel: 'Save' });
	return { data, onSave };
}

const count = () => page.getByRole('spinbutton', { name: 'Count' });
const save = () => page.getByRole('button', { name: 'Save', exact: true });

describe('NumberField', () => {
	it('stores a number, and null when cleared', async () => {
		const { data } = await renderForm();

		await count().fill('42');
		await vi.waitFor(() => expect(data.count).toBe(42));

		await count().fill('');
		await vi.waitFor(() => expect(data.count).toBeNull());
	});

	it('blocks Save while empty and required', async () => {
		const { onSave } = await renderForm();

		await save().click();
		await expect.element(page.getByText('Count is required.')).toBeVisible();
		await expect.element(count()).toHaveAttribute('aria-invalid', 'true');
		await expect.element(count()).toHaveFocus();
		expect(onSave).not.toHaveBeenCalled();

		await count().fill('3');
		await save().click();
		await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());
	});

	it('shows the custom validation message', async () => {
		const { onSave } = await renderForm({ count: 0 });

		await save().click();
		await expect.element(page.getByText('Count must be at least 1.')).toBeVisible();
		expect(onSave).not.toHaveBeenCalled();
	});

	it('is disabled while the form saves', async () => {
		await renderForm({ saving: true, count: 2 });

		await expect.element(count()).toBeDisabled();
	});
});
