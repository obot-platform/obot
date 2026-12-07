import { completeSave, formOutcome, FormValidation } from '$lib/form.svelte';
import { notifications } from '$lib/stores';
import { goto } from '$lib/url';
import { flushSync } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

vi.mock(import('$lib/url'), async (importOriginal) => ({
	...(await importOriginal()),
	goto: vi.fn()
}));

afterEach(() => {
	vi.mocked(goto).mockClear();
});

describe('FormValidation', () => {
	it('hides errors until checked, then only clears fixed fields', async () => {
		const cleanup = $effect.root(() => {});
		const values = $state({ name: '', url: '' });
		const validation = new FormValidation<'name' | 'url'>(() => ({
			...(!values.name && { name: 'Name is required.' }),
			...(!values.url && { url: true as const })
		}));

		expect(validation.has('name')).toBe(false);
		expect(validation.valid).toBe(true);

		expect(await validation.check()).toBe(false);
		expect(validation.message('name')).toBe('Name is required.');
		expect(validation.has('url')).toBe(true);
		expect(validation.message('url')).toBeUndefined();
		expect(validation.attrs('name', 'field-name')).toEqual({
			id: 'field-name',
			'aria-invalid': 'true',
			'aria-describedby': 'field-name-error',
			'data-invalid': ''
		});

		values.name = 'Filter';
		flushSync();
		expect(validation.has('name')).toBe(false);
		expect(validation.attrs('name', 'field-name')['data-invalid']).toBeUndefined();

		expect(
			validation.attrs('name', 'field-name', undefined, { required: true })['aria-invalid']
		).toBe('false');

		values.url = 'https://example.com';
		flushSync();
		expect(await validation.check()).toBe(true);
		cleanup();
	});

	it('does not raise errors on other fields while editing', async () => {
		const cleanup = $effect.root(() => {});
		const values = $state({ name: '', url: 'https://example.com' });
		const validation = new FormValidation<'name' | 'url'>(() => ({
			...(!values.name && { name: 'Name is required.' }),
			...(!values.url && { url: 'URL is required.' })
		}));

		expect(await validation.check()).toBe(false);
		values.url = '';
		flushSync();
		expect(validation.has('url')).toBe(false);
		expect(validation.has('name')).toBe(true);

		values.name = 'x';
		flushSync();
		expect(validation.has('name')).toBe(false);
		values.name = '';
		flushSync();
		expect(validation.has('name')).toBe(true); // still flagged until pruned by an input event

		expect(await validation.check()).toBe(false);
		expect(validation.has('url')).toBe(true);
		cleanup();
	});

	it('keeps a fixed error cleared when an attached form changes state without DOM events', async () => {
		const values = $state({ subjects: [] as string[] });
		const validation = new FormValidation<'subjects'>(() => ({
			...(values.subjects.length === 0 && { subjects: 'Add a user or group.' })
		}));
		const node = document.createElement('div');
		const cleanup = $effect.root(() => {
			validation.attach(node);
		});

		expect(await validation.check()).toBe(false);
		expect(validation.has('subjects')).toBe(true);

		// A picker dialog adds a row, then the trash button removes it: no input/change events.
		values.subjects = ['group-a'];
		flushSync();
		expect(validation.has('subjects')).toBe(false);
		values.subjects = [];
		flushSync();
		expect(validation.has('subjects')).toBe(false);

		expect(await validation.check()).toBe(false);
		expect(validation.has('subjects')).toBe(true);
		cleanup();
	});

	it('shifts index-keyed flags when a row is removed', async () => {
		const cleanup = $effect.root(() => {});
		const rows = $state(['ok', '', '']);
		const validation = new FormValidation<string>(() => {
			const errors: Record<string, string> = {};
			if (!rows[0]) errors.name = 'Name is required.';
			rows.forEach((value, index) => {
				if (!value) errors[`url.${index}`] = 'Required';
			});
			return errors;
		});

		expect(await validation.check()).toBe(false);
		expect(validation.has('url.0')).toBe(false);
		expect(validation.has('url.1')).toBe(true);
		expect(validation.has('url.2')).toBe(true);

		// Drop the valid first row. The blanks keep their errors at the new indexes.
		rows.splice(0, 1);
		validation.removeIndexed('url', 0);
		flushSync();
		expect(validation.has('name')).toBe(false);
		expect(validation.has('url.0')).toBe(true);
		expect(validation.has('url.1')).toBe(true);
		expect(validation.message('url.1')).toBe('Required');

		// Drop a blank. A new blank appended afterward must not inherit that error.
		rows.splice(0, 1);
		validation.removeIndexed('url', 0);
		rows.push('');
		flushSync();
		expect(validation.has('url.0')).toBe(true);
		expect(validation.has('url.1')).toBe(false);

		cleanup();
	});

	it('merges external errors and clears them on reset', async () => {
		const validation = new FormValidation<'condition'>(() => ({}));
		validation.setExternal('condition', 'Invalid condition');
		expect(await validation.check()).toBe(false);
		expect(validation.message('condition')).toBe('Invalid condition');

		validation.setExternal('condition');
		expect(validation.valid).toBe(true);

		validation.setExternal('condition', 'Invalid again');
		validation.reset();
		expect(validation.has('condition')).toBe(false);
	});
});

describe('formOutcome', () => {
	it('fills the shared outcome sentences from the object name', () => {
		expect(formOutcome('Engineering')).toMatchObject({
			created: 'Engineering created.',
			updated: 'Engineering updated.',
			deleted: 'Engineering deleted.'
		});
		expect(formOutcome('  ', 'Access policy').created).toBe('Access policy created.');
		expect(formOutcome(undefined, 'new').created).toBe('new created.');
	});
});

describe('completeSave', () => {
	it('toasts and stays on the page for an existing object', async () => {
		const add = vi.spyOn(notifications, 'add');
		await completeSave({ created: false, message: 'Saved.', href: '/things/1' });
		expect(add).toHaveBeenCalledWith('Saved.', 'success');
		expect(goto).not.toHaveBeenCalled();
		add.mockRestore();
	});

	it('toasts and replaces the URL with the detail route for a new object', async () => {
		const add = vi.spyOn(notifications, 'add');
		await completeSave({ created: true, message: 'Created.', href: '/things/1' });
		expect(add).toHaveBeenCalledWith('Created.', 'success');
		expect(goto).toHaveBeenCalledWith('/things/1', { replaceState: true });
		add.mockRestore();
	});
});
