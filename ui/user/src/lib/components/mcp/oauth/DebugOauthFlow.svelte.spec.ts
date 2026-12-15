import type { OAuthMetadata } from '$lib/services';
import { profile } from '$lib/stores';
import { createMockProfile } from '../../../../tests/helpers/pageData';
import DebugOauthFlow from './DebugOauthFlow.svelte';
import { beforeEach, describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const NOT_SUPPORTED =
	'This MCP server does not use OAuth, so there is no OAuth flow to troubleshoot.';

function renderFlow(oauthMetadata?: OAuthMetadata) {
	// The prop is passed under props because render takes target as the mount point.
	return render(DebugOauthFlow, {
		props: {
			target: {
				path: '/mcp-servers/server-debug-oauth/oauth-debugger',
				oauthMetadata
			}
		}
	});
}

describe('DebugOauthFlow metadata discovery', () => {
	beforeEach(() => {
		profile.current = createMockProfile();
	});

	it('reports that OAuth is not used when discovery found no authorization server', async () => {
		// Servers that initialize without an OAuth challenge are recorded with empty metadata.
		await renderFlow({});

		await expect.element(page.getByText(NOT_SUPPORTED)).toBeVisible();
		await expect.element(page.getByRole('button', { name: 'Continue Next Step' })).toBeDisabled();
	});

	it('allows continuing when authorization server metadata was discovered', async () => {
		await renderFlow({
			authorizationServerUrl: 'https://auth.example.com',
			authorizationServerMetadata: {
				authorization_endpoint: 'https://auth.example.com/authorize',
				token_endpoint: 'https://auth.example.com/token'
			}
		});

		await expect.element(page.getByText(NOT_SUPPORTED)).not.toBeInTheDocument();
		await expect.element(page.getByRole('button', { name: 'Continue Next Step' })).toBeEnabled();
	});

	it('shows the error from discovering metadata', async () => {
		await render(DebugOauthFlow, {
			props: {
				target: {
					path: '/mcp-catalogs/default/entries/entry1/oauth-debugger',
					oauthMetadataError: 'failed to discover OAuth metadata: <b>boom</b>'
				}
			}
		});

		await expect
			.element(page.getByText('failed to discover OAuth metadata: <b>boom</b>'))
			.toBeVisible();
		await expect.element(page.getByRole('button', { name: 'Continue Next Step' })).toBeDisabled();
	});
});
