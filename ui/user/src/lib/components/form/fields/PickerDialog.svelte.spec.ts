import type { PickerConfig, PickerItem } from '../defineForm';
import PickerDialog from './PickerDialog.svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const servers: PickerItem[] = [
	{ id: 'a', name: 'Alpha', owner: 'ops' },
	{ id: 'b', name: 'Beta', owner: 'dev' },
	{ id: 'c', name: 'Gamma', owner: 'dev' }
];

function picker(load: PickerConfig['load']): PickerConfig {
	return {
		title: () => 'Add servers',
		columns: [
			{ key: 'name', title: () => 'Name' },
			{ key: 'owner', title: () => 'Owner' }
		],
		load
	};
}

function deferred<T>() {
	let resolve!: (value: T) => void;
	const promise = new Promise<T>((r) => (resolve = r));
	return { promise, resolve };
}

describe('PickerDialog', () => {
	it('lists loaded items without the excluded ones and confirms the checked items', async () => {
		const load = vi.fn(async () => servers);
		const onConfirm = vi.fn();
		const { component } = await render(PickerDialog, {
			picker: picker(load),
			exclude: ['a'],
			onConfirm
		});

		component.open();

		await expect.element(page.getByRole('checkbox', { name: /^Beta/ })).toBeVisible();
		await expect.element(page.getByRole('checkbox', { name: /^Alpha/ })).not.toBeInTheDocument();
		expect(load).toHaveBeenCalledWith('', expect.any(AbortSignal));

		await page.getByRole('checkbox', { name: /^Gamma/ }).click();
		await page.getByRole('button', { name: 'Add', exact: true }).click();

		expect(onConfirm).toHaveBeenCalledWith([servers[2]]);
	});

	it('searches with the typed query', async () => {
		const load = vi.fn(async (query: string) =>
			servers.filter((item) => String(item.name).toLowerCase().includes(query))
		);
		const { component } = await render(PickerDialog, { picker: picker(load), onConfirm: vi.fn() });

		component.open();
		await page.getByRole('searchbox', { name: 'Search...' }).fill('gam');

		await expect.element(page.getByRole('checkbox', { name: /^Gamma/ })).toBeVisible();
		await expect.element(page.getByRole('checkbox', { name: /^Beta/ })).not.toBeInTheDocument();
		expect(load).toHaveBeenLastCalledWith('gam', expect.any(AbortSignal));
	});

	it('keeps the newest results when an older search resolves last', async () => {
		const first = deferred<PickerItem[]>();
		const second = deferred<PickerItem[]>();
		// The load ignores its abort signal, so only the dialog can drop the stale answer.
		const load = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
		const { component } = await render(PickerDialog, { picker: picker(load), onConfirm: vi.fn() });

		component.open();
		await page.getByRole('searchbox', { name: 'Search...' }).fill('b');
		await vi.waitFor(() => expect(load).toHaveBeenCalledTimes(2));

		second.resolve([servers[1]]);
		await expect.element(page.getByRole('checkbox', { name: /^Beta/ })).toBeVisible();

		first.resolve(servers);
		await new Promise((resolve) => setTimeout(resolve, 50));
		await expect.element(page.getByRole('checkbox', { name: /^Beta/ })).toBeVisible();
		await expect.element(page.getByRole('checkbox', { name: /^Alpha/ })).not.toBeInTheDocument();
	});

	it('shows a load error', async () => {
		const load = vi.fn(async () => {
			throw new Error('Could not list servers.');
		});
		const { component } = await render(PickerDialog, { picker: picker(load), onConfirm: vi.fn() });

		component.open();

		await expect.element(page.getByRole('alert')).toHaveTextContent('Could not list servers.');
	});

	it('shows the empty message when nothing is left to add', async () => {
		const { component } = await render(PickerDialog, {
			picker: { ...picker(async () => servers), empty: () => 'Every server is already added.' },
			exclude: ['a', 'b', 'c'],
			onConfirm: vi.fn()
		});

		component.open();

		await expect.element(page.getByText('Every server is already added.')).toBeVisible();
	});
});
