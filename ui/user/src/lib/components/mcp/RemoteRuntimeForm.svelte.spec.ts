import type { ObotHeader } from '$lib/services';
import { reactive } from '../../../tests/helpers/reactive.svelte';
import RemoteRuntimeForm from './RemoteRuntimeForm.svelte';
import { expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

for (const variant of ['catalog', 'server'] as const) {
	it(`places attribution headers under advanced configuration for ${variant}`, async () => {
		await render(RemoteRuntimeForm, {
			variant,
			config: reactive(
				variant === 'catalog'
					? { fixedURL: 'https://example.com/mcp' }
					: { url: 'https://example.com/mcp' }
			),
			injectObotHeaders: []
		});
		const section = page.getByText('Inject Obot headers', { exact: true });
		await expect.element(section).not.toBeInTheDocument();
		await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
		await expect.element(section).toBeVisible();
	});

	it(`handles saved attribution selections when closing advanced configuration for ${variant}`, async () => {
		const selections = reactive({ headers: ['X-Obot-User-Id'] as ObotHeader[] });
		await render(RemoteRuntimeForm, {
			variant,
			config: reactive(
				variant === 'catalog'
					? { fixedURL: 'https://example.com/mcp' }
					: { url: 'https://example.com/mcp' }
			),
			get injectObotHeaders() {
				return selections.headers;
			},
			set injectObotHeaders(value) {
				selections.headers = value ?? [];
			}
		});
		await expect.element(page.getByText('Inject Obot headers', { exact: true })).toBeVisible();
		await page
			.getByRole('button', {
				name:
					variant === 'catalog' ? 'Reset Advanced Configuration' : 'Hide Advanced Configuration',
				exact: true
			})
			.click();
		await vi.waitFor(() =>
			expect(selections.headers).toEqual(variant === 'catalog' ? [] : ['X-Obot-User-Id'])
		);
		await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
		if (variant === 'catalog') {
			await page.getByRole('switch', { name: 'Enable Obot header injection', exact: true }).click();
		}
		const checkbox = page.getByRole('switch', { name: 'X-Obot-User-Id', exact: true });
		if (variant === 'catalog') {
			await expect.element(checkbox).not.toBeChecked();
		} else {
			await expect.element(checkbox).toBeChecked();
		}
	});
}

for (const variant of ['catalog', 'server'] as const) {
	it(`places localhost OAuth under advanced configuration for ${variant}`, async () => {
		await render(RemoteRuntimeForm, {
			variant,
			config: reactive(
				variant === 'catalog'
					? { fixedURL: 'https://example.com/mcp' }
					: { url: 'https://example.com/mcp' }
			)
		});
		const toggle = page.getByRole('switch', { name: /Localhost OAuth callback/ });
		await expect.element(toggle).not.toBeInTheDocument();
		await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
		await expect.element(toggle).toBeVisible();
		const path = page.getByLabelText('Callback path');
		await expect.element(path).not.toBeInTheDocument();
		await toggle.click();
		await expect.element(path).toBeEnabled();
		await path.fill('/custom/callback');
		await toggle.click();
		await expect.element(path).not.toBeInTheDocument();
		await toggle.click();
		await expect.element(path).toHaveValue('/custom/callback');
	});
}

it('opens advanced configuration for an existing localhost OAuth setting', async () => {
	await render(RemoteRuntimeForm, {
		config: reactive({
			fixedURL: 'https://example.com/mcp',
			localhostCallbackEnabled: true,
			localhostCallbackPath: '/custom'
		})
	});
	await expect
		.element(page.getByRole('switch', { name: /Localhost OAuth callback/ }))
		.toBeChecked();
	await expect.element(page.getByLabelText('Callback path')).toBeEnabled();
	await expect.element(page.getByLabelText('Callback path')).toHaveValue('/custom');
});

it('clears localhost callback settings when resetting a catalog entry', async () => {
	const config = reactive({
		fixedURL: 'https://example.com/mcp',
		localhostCallbackEnabled: true,
		localhostCallbackPath: '/custom'
	});
	await render(RemoteRuntimeForm, { variant: 'catalog', config });
	await page.getByRole('button', { name: 'Reset Advanced Configuration' }).click();
	expect(config.localhostCallbackEnabled).toBeUndefined();
	expect(config.localhostCallbackPath).toBeUndefined();
	await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
	const toggle = page.getByRole('switch', { name: /Localhost OAuth callback/ });
	await expect.element(toggle).not.toBeChecked();
	await toggle.click();
	await expect.element(page.getByLabelText('Callback path')).toHaveValue('');
});

it('preserves localhost callback settings when hiding server configuration', async () => {
	await render(RemoteRuntimeForm, {
		variant: 'server',
		config: reactive({
			url: 'https://example.com/mcp',
			localhostCallbackEnabled: true,
			localhostCallbackPath: '/custom'
		})
	});
	await page.getByRole('button', { name: 'Hide Advanced Configuration' }).click();
	await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
	await expect
		.element(page.getByRole('switch', { name: /Localhost OAuth callback/ }))
		.toBeChecked();
	await expect.element(page.getByLabelText('Callback path')).toHaveValue('/custom');
});

it('hides read-only catalog configuration and preserves its values', async () => {
	const config = reactive({
		fixedURL: 'https://example.com/mcp',
		localhostCallbackEnabled: true,
		localhostCallbackPath: '/custom'
	});
	await render(RemoteRuntimeForm, { variant: 'catalog', readonly: true, config });

	await page.getByRole('button', { name: 'Hide Advanced Configuration', exact: true }).click();
	await expect.element(page.getByLabelText('Callback path')).not.toBeInTheDocument();
	await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
	await expect.element(page.getByLabelText('Callback path')).toHaveValue('/custom');
	await expect.element(page.getByLabelText('Callback path')).toBeDisabled();
});

type CatalogConfig = Record<string, unknown> & { fixedURL?: string };
const advancedCases: {
	name: string;
	config: Record<string, unknown>;
	cleared: (config: CatalogConfig) => void;
}[] = [
	{
		name: 'headers',
		config: { headers: [{ key: 'X-Key', name: 'X-Key', description: '', value: '' }] },
		cleared: (config) => expect(config.headers).toEqual([])
	},
	{
		name: 'static OAuth',
		config: { staticOAuthRequired: true },
		cleared: (config) => expect(config.staticOAuthRequired).toBe(false)
	},
	{
		name: 'hostname',
		config: { hostname: 'example.com' },
		cleared: (config) => expect(config.hostname).toBeUndefined()
	},
	{
		name: 'URL template',
		config: { urlTemplate: 'https://${HOST}/mcp' },
		cleared: (config) => expect(config.urlTemplate).toBeUndefined()
	},
	{
		name: 'localhost callback',
		config: { localhostCallbackEnabled: true, localhostCallbackPath: '/cb' },
		cleared: (config) => {
			expect(config.localhostCallbackEnabled).toBeUndefined();
			expect(config.localhostCallbackPath).toBeUndefined();
		}
	}
];

for (const tc of advancedCases) {
	it(`resets ${tc.name} on a catalog entry`, async () => {
		const config = reactive<CatalogConfig>({ fixedURL: 'https://example.com/mcp', ...tc.config });
		await render(RemoteRuntimeForm, { variant: 'catalog', config });
		await page.getByRole('button', { name: 'Reset Advanced Configuration', exact: true }).click();
		tc.cleared(config);
		await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
		await expect
			.element(page.getByRole('button', { name: 'Hide Advanced Configuration', exact: true }))
			.toBeVisible();
	});
}

it('hides an empty catalog section and offers reset once a header is added', async () => {
	await render(RemoteRuntimeForm, {
		variant: 'catalog',
		config: reactive({ fixedURL: 'https://example.com/mcp', headers: [] })
	});
	await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
	await expect
		.element(page.getByRole('button', { name: 'Hide Advanced Configuration', exact: true }))
		.toBeVisible();
	await page.getByRole('button', { name: 'Header', exact: true }).click();
	await expect
		.element(page.getByRole('button', { name: 'Reset Advanced Configuration', exact: true }))
		.toBeVisible();
});

it('returns to the exact URL input after resetting hostname mode', async () => {
	await render(RemoteRuntimeForm, {
		variant: 'catalog',
		config: reactive({ hostname: 'example.com' })
	});
	await page.getByRole('button', { name: 'Reset Advanced Configuration', exact: true }).click();
	await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
	await expect.element(page.getByLabelText('Exact URL', { exact: true })).toBeVisible();
});

const staticOAuthConfig = () =>
	reactive<CatalogConfig>({ fixedURL: 'https://example.com/mcp', staticOAuthRequired: true });
const confirmDialog = () => page.getByRole('dialog');
const resetButton = () =>
	page.getByRole('button', { name: 'Reset Advanced Configuration', exact: true });
const staticOAuthSwitch = () => page.getByRole('switch', { name: 'Disable Static OAuth' });

it('confirms before reset discards stored OAuth credentials', async () => {
	const config = staticOAuthConfig();
	await render(RemoteRuntimeForm, { variant: 'catalog', config, oauthCredentialsConfigured: true });
	await resetButton().click();
	await expect.element(confirmDialog()).toBeVisible();
	await page.getByRole('button', { name: 'Cancel' }).click();
	expect(config.staticOAuthRequired).toBe(true);
	await expect.element(resetButton()).toBeVisible();

	await resetButton().click();
	await page.getByRole('button', { name: 'Continue', exact: true }).click();
	expect(config.staticOAuthRequired).toBe(false);
	await expect
		.element(page.getByRole('button', { name: 'Advanced Configuration', exact: true }))
		.toBeVisible();
});

it('confirms before turning static OAuth off with stored credentials', async () => {
	const config = staticOAuthConfig();
	await render(RemoteRuntimeForm, { variant: 'catalog', config, oauthCredentialsConfigured: true });
	await staticOAuthSwitch().click();
	await expect.element(confirmDialog()).toBeVisible();
	await page.getByRole('button', { name: 'Cancel' }).click();
	expect(config.staticOAuthRequired).toBe(true);
	await expect.element(staticOAuthSwitch()).toBeChecked();

	await staticOAuthSwitch().click();
	await page.getByRole('button', { name: 'Continue', exact: true }).click();
	expect(config.staticOAuthRequired).toBe(false);
});

it('confirms from the static OAuth header button', async () => {
	const config = staticOAuthConfig();
	await render(RemoteRuntimeForm, { variant: 'catalog', config, oauthCredentialsConfigured: true });
	await page.getByRole('button', { name: /^Static OAuth/ }).click();
	await expect.element(confirmDialog()).toBeVisible();
	expect(config.staticOAuthRequired).toBe(true);
});

it('does not confirm without stored credentials', async () => {
	const config = staticOAuthConfig();
	await render(RemoteRuntimeForm, { variant: 'catalog', config });
	await staticOAuthSwitch().click();
	expect(config.staticOAuthRequired).toBe(false);
	await expect.element(confirmDialog()).not.toBeInTheDocument();
});

it('does not confirm when turning static OAuth on', async () => {
	const config = reactive<CatalogConfig>({
		fixedURL: 'https://example.com/mcp',
		staticOAuthRequired: false,
		headers: [{ key: 'X-Key', name: 'X-Key', description: '', value: '' }]
	});
	await render(RemoteRuntimeForm, { variant: 'catalog', config, oauthCredentialsConfigured: true });
	await page.getByRole('switch', { name: 'Enable Static OAuth' }).click();
	expect(config.staticOAuthRequired).toBe(true);
	await expect.element(confirmDialog()).not.toBeInTheDocument();
});

it('hides read-only catalog configuration with stored credentials without confirming', async () => {
	const config = staticOAuthConfig();
	await render(RemoteRuntimeForm, {
		variant: 'catalog',
		readonly: true,
		config,
		oauthCredentialsConfigured: true
	});
	await page.getByRole('button', { name: 'Hide Advanced Configuration', exact: true }).click();
	await expect.element(confirmDialog()).not.toBeInTheDocument();
	expect(config.staticOAuthRequired).toBe(true);
});

it('keeps headers it does not display when resetting a catalog entry', async () => {
	const headers = [{ key: 'X-Key', name: 'X-Key', description: '', value: '' }];
	const config = reactive<CatalogConfig>({ hostname: 'example.com', headers });
	await render(RemoteRuntimeForm, { variant: 'catalog', hideHeaders: true, config });
	await resetButton().click();
	expect(config.hostname).toBeUndefined();
	expect(config.headers).toEqual(headers);
	await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
	await expect
		.element(page.getByRole('button', { name: 'Hide Advanced Configuration', exact: true }))
		.toBeVisible();
});

it('offers reset instead of hide once hostname mode is chosen', async () => {
	await render(RemoteRuntimeForm, {
		variant: 'catalog',
		config: reactive({ fixedURL: '' })
	});
	await page.getByRole('button', { name: 'Advanced Configuration', exact: true }).click();
	await page.getByRole('combobox').click();
	await page.getByRole('button', { name: 'Hostname', exact: true }).click();
	await resetButton().click();
	await expect.element(page.getByLabelText('URL', { exact: true })).toBeEnabled();
});
