import type { Fetcher, Profile } from '$lib/services';
import {
	getCreatedEntryUrl,
	getMCPCatalogEntry,
	getMCPFilterKind,
	getMCPCatalogServer,
	getSingleOrRemoteMcpServer
} from './utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const adminService = {
	getMCPCatalogEntry: vi.fn(),
	getMCPCatalogServer: vi.fn()
};

const userService = {
	getMCP: vi.fn(),
	getMcpCatalogServer: vi.fn(),
	getSingleOrRemoteMcpServer: vi.fn(),
	getWorkspaceMCPCatalogEntry: vi.fn(),
	getWorkspaceMCPCatalogServer: vi.fn(),
	getWorkspaceCatalogEntryServer: vi.fn()
};

vi.mock('$lib/services', () => ({
	get AdminService() {
		return adminService;
	},
	get UserService() {
		return userService;
	}
}));

const fetch = vi.fn() as unknown as Fetcher;
const admin = { hasAdminAccess: () => true } as Profile;
const user = { hasAdminAccess: () => false } as Profile;

function urlFor(search: string) {
	return new URL(`https://obot.example.com/mcp-servers/c/entry-1${search}`);
}

describe('mcp-servers route loaders', () => {
	beforeEach(() => {
		vi.clearAllMocks();
	});

	describe('navigating from the Connectors list', () => {
		const url = urlFor('?from=connectors');

		it('loads catalog entries through the permissive user endpoint for admins', () => {
			getMCPCatalogEntry('entry-1', url, admin, fetch);

			expect(userService.getMCP).toHaveBeenCalledWith('entry-1', { fetch });
			expect(adminService.getMCPCatalogEntry).not.toHaveBeenCalled();
			expect(userService.getWorkspaceMCPCatalogEntry).not.toHaveBeenCalled();
		});

		it('loads multi-user servers through the permissive user endpoint for admins', () => {
			getMCPCatalogServer('server-1', url, admin, fetch);

			expect(userService.getMcpCatalogServer).toHaveBeenCalledWith('server-1', { fetch });
			expect(adminService.getMCPCatalogServer).not.toHaveBeenCalled();
		});

		it('ignores a workspace id carried in the url', () => {
			getMCPCatalogEntry('entry-1', urlFor('?from=connectors&wid=ws-1'), admin, fetch);
			getSingleOrRemoteMcpServer(
				'server-1',
				'entry-1',
				urlFor('?from=connectors&wid=ws-1'),
				admin,
				fetch
			);

			expect(userService.getMCP).toHaveBeenCalledWith('entry-1', { fetch });
			expect(userService.getSingleOrRemoteMcpServer).toHaveBeenCalledWith('server-1', { fetch });
			expect(userService.getWorkspaceMCPCatalogEntry).not.toHaveBeenCalled();
			expect(userService.getWorkspaceCatalogEntryServer).not.toHaveBeenCalled();
		});
	});

	describe('navigating from the Entries table', () => {
		it('loads catalog entries through the admin endpoint', () => {
			getMCPCatalogEntry('entry-1', urlFor(''), admin, fetch);

			expect(adminService.getMCPCatalogEntry).toHaveBeenCalledWith('default', 'entry-1', { fetch });
			expect(userService.getMCP).not.toHaveBeenCalled();
		});

		it('loads workspace-owned entries through the workspace endpoint', () => {
			getMCPCatalogEntry('entry-1', urlFor('?wid=ws-1'), admin, fetch);

			expect(userService.getWorkspaceMCPCatalogEntry).toHaveBeenCalledWith('ws-1', 'entry-1', {
				fetch
			});
			expect(adminService.getMCPCatalogEntry).not.toHaveBeenCalled();
		});

		it('loads multi-user servers through the admin and workspace endpoints', () => {
			getMCPCatalogServer('server-1', urlFor(''), admin, fetch);
			getMCPCatalogServer('server-2', urlFor('?wid=ws-1'), admin, fetch);

			expect(adminService.getMCPCatalogServer).toHaveBeenCalledWith('default', 'server-1', {
				fetch
			});
			expect(userService.getWorkspaceMCPCatalogServer).toHaveBeenCalledWith('ws-1', 'server-2', {
				fetch
			});
		});

		it('loads workspace-owned instances through the workspace endpoint', () => {
			getSingleOrRemoteMcpServer('server-1', 'entry-1', urlFor('?wid=ws-1'), admin, fetch);

			expect(userService.getWorkspaceCatalogEntryServer).toHaveBeenCalledWith(
				'ws-1',
				'entry-1',
				'server-1',
				{ fetch }
			);
		});
	});

	describe('navigating to a newly created entry', () => {
		it('sends catalog entries to the entry route', () => {
			expect(getCreatedEntryUrl('entry-1', 'hosted', 'Catalog entry updated successfully!')).toBe(
				'/mcp-servers/c/entry-1'
			);
		});

		it('prompts the OAuth setup a remote entry still needs', () => {
			expect(getCreatedEntryUrl('entry-1', 'remote', 'requires-oauth-config')).toBe(
				'/mcp-servers/c/entry-1?configure-oauth=true'
			);
		});

		it('sends multi-user servers to the server route without a prompt', () => {
			expect(getCreatedEntryUrl('server-1', 'multi')).toBe('/mcp-servers/s/server-1');
		});
	});

	it('always uses the user endpoints for non-admins', () => {
		getMCPCatalogEntry('entry-1', urlFor('?wid=ws-1'), user, fetch);
		getMCPCatalogServer('server-1', urlFor('?wid=ws-1'), user, fetch);

		expect(userService.getMCP).toHaveBeenCalledWith('entry-1', { fetch });
		expect(userService.getMcpCatalogServer).toHaveBeenCalledWith('server-1', { fetch });
		expect(adminService.getMCPCatalogEntry).not.toHaveBeenCalled();
		expect(adminService.getMCPCatalogServer).not.toHaveBeenCalled();
	});
});

describe('getMCPFilterKind', () => {
	it('classifies filters by what backs them', () => {
		expect(getMCPFilterKind({ guardrail: { guardrailIDs: ['gp1'], action: 'block' } })).toBe(
			'guardrail'
		);
		expect(
			getMCPFilterKind({
				systemMCPServerCatalogEntryID: 'sce1',
				mcpServerManifest: { runtime: 'containerized' }
			})
		).toBe('builtin');
		expect(getMCPFilterKind({ url: 'https://example.com/hook' })).toBe('webhook');
		expect(getMCPFilterKind({ url: 'https://example.com/hook', stage: 'content' })).toBe('webhook');
		expect(getMCPFilterKind({ mcpServerManifest: { runtime: 'npx' } })).toBe('mcpServer');
	});

	it('classifies authorization-stage filters as authorization, whatever backs them', () => {
		expect(
			getMCPFilterKind({ stage: 'authorization', url: 'https://policy.example/evaluate' })
		).toBe('authorization');
		expect(
			getMCPFilterKind({
				stage: 'authorization',
				mcpServerManifest: { runtime: 'containerized' },
				toolName: 'authorize'
			})
		).toBe('authorization');
		expect(
			getMCPFilterKind({
				stage: 'authorization',
				systemMCPServerCatalogEntryID: 'sce1',
				toolName: 'authorize'
			})
		).toBe('authorization');
	});
});
