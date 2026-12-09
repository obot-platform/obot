import {
	discoverOAuthDebuggerEntryMetadata,
	exchangeMCPServerOAuthDebuggerToken,
	getMCPServerOAuthDebuggerAuthorizationURL,
	oauthDebuggerEntryPath,
	oauthDebuggerPath,
	registerMcpServerOAuthDebuggerClient
} from './operations';
import { afterEach, expect, it, vi } from 'vitest';

afterEach(() => vi.unstubAllGlobals());

function stubFetch() {
	const fetcher = vi.fn().mockImplementation(() =>
		Promise.resolve(
			new Response(JSON.stringify({}), {
				status: 200,
				headers: { 'content-type': 'application/json' }
			})
		)
	);
	vi.stubGlobal('fetch', fetcher);
	return fetcher;
}

it.each([
	{
		name: 'standalone',
		server: { id: 'ms1test', mcpCatalogID: '' },
		base: '/api/mcp-servers/ms1test'
	},
	{
		name: 'catalog',
		server: { id: 'ms1test', mcpCatalogID: 'default' },
		base: '/api/mcp-catalogs/default/servers/ms1test'
	},
	{
		name: 'workspace',
		server: { id: 'ms1test', mcpCatalogID: '', powerUserWorkspaceID: 'workspace1' },
		base: '/api/workspaces/workspace1/servers/ms1test'
	}
])(
	'routes OAuth debugger actions for a $name server to its scoped endpoints',
	async ({ server, base }) => {
		const fetcher = stubFetch();
		const path = oauthDebuggerPath(server);
		await registerMcpServerOAuthDebuggerClient(path);
		await getMCPServerOAuthDebuggerAuthorizationURL(path, { state: 'state' });
		await exchangeMCPServerOAuthDebuggerToken(path, { code: 'code', state: 'state' });
		expect(fetcher.mock.calls.map(([url]) => new URL(url, 'http://localhost').pathname)).toEqual([
			`${base}/oauth-debugger/client`,
			`${base}/oauth-debugger/authorization-url`,
			`${base}/oauth-debugger/token`
		]);
	}
);

it.each([
	{
		entity: 'catalog' as const,
		base: '/api/mcp-catalogs/default/entries/entry1'
	},
	{
		entity: 'workspace' as const,
		base: '/api/workspaces/default/entries/entry1'
	}
])(
	'routes OAuth debugger actions for a $entity entry with its configuration',
	async ({ entity, base }) => {
		const fetcher = stubFetch();
		const path = oauthDebuggerEntryPath(entity, 'default', 'entry1');
		const config = { config: { KEY: 'value' }, url: 'https://mcp.example.com' };
		await discoverOAuthDebuggerEntryMetadata(path, config);
		await registerMcpServerOAuthDebuggerClient(path, config);
		await getMCPServerOAuthDebuggerAuthorizationURL(path, { ...config, state: 'state' });
		await exchangeMCPServerOAuthDebuggerToken(path, { ...config, code: 'code', state: 'state' });
		expect(fetcher.mock.calls.map(([url]) => new URL(url, 'http://localhost').pathname)).toEqual([
			`${base}/oauth-debugger/metadata`,
			`${base}/oauth-debugger/client`,
			`${base}/oauth-debugger/authorization-url`,
			`${base}/oauth-debugger/token`
		]);
		for (const [, init] of fetcher.mock.calls) {
			expect(JSON.parse(init.body)).toMatchObject(config);
		}
	}
);
