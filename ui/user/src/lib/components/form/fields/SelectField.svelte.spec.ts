import Form from '../Form.svelte';
import { defineForm, selectField } from '../defineForm';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

type Draft = { tier: string };

const options = [
	{ id: 'basic', label: 'Basic' },
	{ id: 'pro', label: 'Pro' },
	{ id: 'legacy', label: 'Legacy', disabled: true }
];

async function renderForm(control: 'select' | 'radio', props: { saving?: boolean } = {}) {
	const layout = defineForm<Draft>([
		selectField('tier', {
			label: () => 'Tier',
			required: true,
			control,
			options,
			placeholder: () => 'Pick a tier'
		})
	]);
	const data = $state<Draft>({ tier: '' });
	const onSave = vi.fn();
	await render(Form<Draft>, { data, layout, onSave, saving: props.saving, saveLabel: 'Save' });
	return { data, onSave };
}

const save = () => page.getByRole('button', { name: 'Save', exact: true });

describe('SelectField', () => {
	describe('select control', () => {
		const tier = () => page.getByRole('combobox', { name: 'Tier' });

		it('stores the chosen option id', async () => {
			const { data } = await renderForm('select');

			await tier().click();
			await page.getByRole('button', { name: 'Pro' }).click();

			await vi.waitFor(() => expect(data.tier).toBe('pro'));
			await expect.element(tier()).toHaveTextContent('Pro');
		});

		it('blocks Save while empty, marks the combobox invalid and links the message', async () => {
			const { onSave } = await renderForm('select');

			await save().click();
			await expect.element(page.getByText('Tier is required.')).toBeVisible();
			await expect.element(tier()).toHaveAttribute('aria-invalid', 'true');
			await expect.element(tier()).toHaveAttribute('aria-describedby', 'tier-error');
			expect(onSave).not.toHaveBeenCalled();

			await tier().click();
			await page.getByRole('button', { name: 'Basic' }).click();
			await expect.element(tier()).not.toHaveAttribute('aria-invalid', 'true');
			await save().click();
			await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());
		});
	});

	describe('radio control', () => {
		it('stores the checked option and keeps disabled options unselectable', async () => {
			const { data } = await renderForm('radio');

			await expect.element(page.getByRole('radio', { name: 'Legacy' })).toBeDisabled();
			await page.getByRole('radio', { name: 'Pro' }).click();

			await vi.waitFor(() => expect(data.tier).toBe('pro'));
			await expect.element(page.getByRole('radio', { name: 'Pro' })).toBeChecked();
		});

		it('shows the required message when nothing is checked', async () => {
			const { onSave } = await renderForm('radio');

			await save().click();
			await expect.element(page.getByText('Tier is required.')).toBeVisible();
			expect(onSave).not.toHaveBeenCalled();
		});

		it('disables every option while the form saves', async () => {
			await renderForm('radio', { saving: true });

			await expect.element(page.getByRole('radio', { name: 'Basic' })).toBeDisabled();
			await expect.element(page.getByRole('radio', { name: 'Pro' })).toBeDisabled();
		});
	});
});
