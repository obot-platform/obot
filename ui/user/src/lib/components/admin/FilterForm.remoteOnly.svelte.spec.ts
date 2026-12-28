import { version } from '$lib/stores';
import { preparePageData } from '../../../tests/helpers/pageData';
import { getVersionResponse } from '../../../tests/mocks/data';
import FilterForm from './FilterForm.svelte';
import { afterEach, describe, expect, it } from 'vitest';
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
});
