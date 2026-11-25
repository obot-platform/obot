import type { FormValidation } from '$lib/form.svelte';
import Form from './Form.svelte';
import { defineForm, stringField } from './defineForm';
import { createRawSnippet } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page, userEvent } from 'vitest/browser';

type Draft = { name: string; note: string };

const layout = defineForm<Draft>([
	stringField('name', { label: () => 'Name', required: true, domId: 'draft-name' }),
	stringField('note', {
		label: () => 'Note',
		domId: 'draft-note',
		describedBy: () => 'shared-note'
	})
]);

const footer = createRawSnippet(() => ({
	render: () =>
		'<div><button type="submit" data-form-action="save">Save</button><button type="submit">Preview</button></div>'
}));

function renderForm(
	props: {
		onSave?: (validation: FormValidation<string>) => void | Promise<void>;
		checkOnSubmit?: boolean;
		submitAction?: string;
	} = {}
) {
	const data = $state<Draft>({ name: '', note: '' });
	render(Form<Draft>, { data, layout, footer, ...props });
	return data;
}

const name = () => page.getByRole('textbox', { name: 'Name' });
const save = () => page.getByRole('button', { name: 'Save', exact: true });

describe('Form', () => {
	it('blocks Save on invalid fields, focuses the first one, then saves once fixed', async () => {
		const onSave = vi.fn();
		renderForm({ onSave });

		await save().click();
		await expect.element(name()).toHaveAttribute('aria-invalid', 'true');
		await expect.element(name()).toHaveFocus();
		expect(onSave).not.toHaveBeenCalled();

		await name().fill('Draft');
		await expect.element(name()).not.toHaveAttribute('aria-invalid', 'true');
		await save().click();
		await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());
	});

	it('ignores submit buttons that do not carry the submit action, but not Enter', async () => {
		const onSave = vi.fn();
		renderForm({ onSave, submitAction: 'save' });
		await name().fill('Draft');

		await page.getByRole('button', { name: 'Preview' }).click();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(onSave).not.toHaveBeenCalled();

		await save().click();
		await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());

		await name().click();
		await userEvent.keyboard('{Enter}');
		await vi.waitFor(() => expect(onSave).toHaveBeenCalledTimes(2));
	});

	it('runs onSave without checking when checkOnSubmit is false', async () => {
		const onSave = vi.fn();
		renderForm({ onSave, checkOnSubmit: false });

		await save().click();
		await vi.waitFor(() => expect(onSave).toHaveBeenCalledOnce());
		await expect.element(name()).not.toHaveAttribute('aria-invalid', 'true');
	});

	it('keeps a server error after save, then clears it so the next save re-runs the check', async () => {
		let attempts = 0;
		const onSave = vi.fn((validation: FormValidation<string>) => {
			attempts += 1;
			if (attempts === 1) validation.setExternal('name', 'Name is taken.');
		});
		renderForm({ onSave });
		await name().fill('Taken');

		await save().click();
		await expect.element(page.getByText('Name is taken.')).toBeVisible();
		await expect.element(name()).toHaveAttribute('aria-invalid', 'true');

		await save().click();
		await vi.waitFor(() => expect(onSave).toHaveBeenCalledTimes(2));
		await expect.element(page.getByText('Name is taken.')).not.toBeInTheDocument();
		await expect.element(name()).not.toHaveAttribute('aria-invalid', 'true');
	});
});
