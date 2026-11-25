import Form from '../Form.svelte';
import { defineForm, stringListField } from '../defineForm';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

type Draft = { urls: string[] };

const layout = defineForm<Draft>([
	stringListField('urls', {
		label: () => 'URLs',
		required: true,
		addLabel: () => 'Add URL',
		removeLabel: (index) => `Remove URL ${index + 1}`,
		placeholder: () => 'https://example.com',
		validateItem: (value) =>
			value.startsWith('https://') ? undefined : 'Enter a URL that starts with https://.'
	})
]);

async function renderForm(props: { saving?: boolean; urls?: string[] } = {}) {
	const data = $state<Draft>({ urls: props.urls ?? [] });
	const onSave = vi.fn();
	await render(Form<Draft>, { data, layout, onSave, saving: props.saving, saveLabel: 'Save' });
	return { data, onSave };
}

const add = () => page.getByRole('button', { name: 'Add URL' });
const save = () => page.getByRole('button', { name: 'Save', exact: true });
const row = (index: number) => page.getByPlaceholder('https://example.com').nth(index);

describe('StringListField', () => {
	it('adds, edits and removes rows', async () => {
		const { data } = await renderForm();

		await add().click();
		await row(0).fill('https://a.test');
		await add().click();
		await row(1).fill('https://b.test');
		await vi.waitFor(() => expect(data.urls).toEqual(['https://a.test', 'https://b.test']));

		await page.getByRole('button', { name: 'Remove URL 1' }).click();
		await vi.waitFor(() => expect(data.urls).toEqual(['https://b.test']));
	});

	it('requires at least one row', async () => {
		const { onSave } = await renderForm();

		await save().click();
		await expect.element(page.getByText('URLs is required.')).toBeVisible();
		await expect.element(add()).toHaveFocus();
		expect(onSave).not.toHaveBeenCalled();
	});

	it('flags the invalid row, and drops its error when that row is removed', async () => {
		const { onSave } = await renderForm({ urls: ['https://ok.test', 'ftp://bad.test'] });

		await save().click();
		await expect.element(row(1)).toHaveAttribute('aria-invalid', 'true');
		await expect.element(row(0)).toHaveAttribute('aria-invalid', 'false');
		await expect.element(page.getByText('Enter a URL that starts with https://.')).toBeVisible();
		expect(onSave).not.toHaveBeenCalled();

		await page.getByRole('button', { name: 'Remove URL 2' }).click();
		await expect
			.element(page.getByText('Enter a URL that starts with https://.'))
			.not.toBeInTheDocument();
		await save().click();
		await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());
	});

	it('locks rows and buttons while the form saves', async () => {
		await renderForm({ saving: true, urls: ['https://a.test'] });

		await expect.element(row(0)).toBeDisabled();
		await expect.element(page.getByRole('button', { name: 'Remove URL 1' })).toBeDisabled();
		await expect.element(add()).toBeDisabled();
	});
});
