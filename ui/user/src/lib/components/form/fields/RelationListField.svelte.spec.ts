import Form from '../Form.svelte';
import { defineForm, relationField, type PickerItem } from '../defineForm';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page, userEvent } from 'vitest/browser';

type Server = { id: string; name: string; owner: string };
type Draft = { servers: Server[] };

const catalog: PickerItem[] = [
	{ id: 'a', name: 'Alpha', owner: 'ops' },
	{ id: 'b', name: 'Beta', owner: 'dev' }
];

const layout = defineForm<Draft>([
	relationField('servers', {
		label: () => 'Servers',
		required: true,
		itemLabel: () => 'server',
		addLabel: () => 'Add server',
		emptyMessage: () => 'No servers yet.',
		removeLabel: () => 'Remove server',
		columns: [
			{ key: 'name', title: () => 'Name' },
			{ key: 'owner', title: () => 'Owner' }
		],
		resolveRows: (value) => value as Server[],
		picker: {
			title: () => 'Add servers',
			columns: [{ key: 'name', title: () => 'Name' }],
			load: async () => catalog
		},
		mapSelection: (selected) =>
			selected.map((item) => ({ id: item.id, name: item.name, owner: item.owner }))
	})
]);

async function renderForm(props: { saving?: boolean; servers?: Server[] } = {}) {
	const data = $state<Draft>({ servers: props.servers ?? [] });
	const onSave = vi.fn();
	await render(Form<Draft>, { data, layout, onSave, saving: props.saving, saveLabel: 'Save' });
	return { data, onSave };
}

const alpha: Server = { id: 'a', name: 'Alpha', owner: 'ops' };
const add = () => page.getByRole('button', { name: 'Add server' });
const save = () => page.getByRole('button', { name: 'Save', exact: true });

describe('RelationListField', () => {
	it('shows the empty message when there are no rows', async () => {
		await renderForm();
		await expect.element(page.getByText('No servers yet.')).toBeVisible();
	});

	it('renders each value as a row with its columns', async () => {
		await renderForm({ servers: [alpha] });

		const rows = page.getByRole('listitem');
		await expect.element(rows.getByText('Alpha', { exact: true })).toBeVisible();
		await expect.element(rows.getByText('ops', { exact: true })).toBeVisible();
	});

	it('requires at least one row', async () => {
		const { onSave } = await renderForm();

		await save().click();
		await expect.element(page.getByText('Add at least one server.')).toBeVisible();
		expect(onSave).not.toHaveBeenCalled();
	});

	it('adds picked items, skipping ones already in the list', async () => {
		const { data } = await renderForm({ servers: [alpha] });

		await add().click();
		await expect.element(page.getByRole('checkbox', { name: 'Alpha' })).not.toBeInTheDocument();
		await page.getByRole('checkbox', { name: 'Beta' }).click();
		await page.getByRole('button', { name: 'Add', exact: true }).click();

		await vi.waitFor(() =>
			expect(data.servers).toEqual([alpha, { id: 'b', name: 'Beta', owner: 'dev' }])
		);
	});

	it('does not submit the form when Enter is pressed in the picker search', async () => {
		const { onSave } = await renderForm({ servers: [alpha] });

		await add().click();
		await page.getByRole('searchbox', { name: 'Search...' }).click();
		await userEvent.keyboard('{Enter}');

		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(onSave).not.toHaveBeenCalled();
		await expect.element(page.getByRole('dialog', { name: 'Add servers' })).toBeVisible();
	});

	it('removes a row', async () => {
		const { data } = await renderForm({ servers: [alpha] });

		await page.getByRole('button', { name: 'Remove server' }).click();

		await vi.waitFor(() => expect(data.servers).toEqual([]));
		await expect.element(page.getByText('No servers yet.')).toBeVisible();
	});

	it('locks add and remove while the form saves', async () => {
		await renderForm({ saving: true, servers: [alpha] });

		await expect.element(add()).toBeDisabled();
		await expect.element(page.getByRole('button', { name: 'Remove server' })).toBeDisabled();
	});
});
