import { createMCPCatalogEntry, createVMCP, createVMCPComponent } from '../../../tests/helpers/mcp';
import { AiClient } from '../user/constants';
import { SHORT_DESCRIPTION_MAX_LENGTH } from './constants';
import type { RectLike } from './types';
import {
	appendComponentLabel,
	borderAnchor,
	buildMcpServerFilterOptions,
	buildConnectAllSnippets,
	buildVMcpComponentFilterOptions,
	buildWirePath,
	catalogConfigurationFields,
	catalogEntryToVMCPComponent,
	hasVMcpComponentConfiguration,
	configurationForSnapshotUpdate,
	configurationRetainingOmittedRequired,
	configurationWithRevealedValues,
	distanceToRect,
	filterMcpServersByCategories,
	filterVMcps,
	isJoinedComponentLabel,
	isWorkspaceOwned,
	joinComponentLabels,
	matchesQuery,
	queryMatchScore,
	sortMcpServers,
	sortVMcps,
	vmcpComponentDiffServers,
	vmcpTunnelAssignmentErrors,
	vmcpComponentForConnection,
	vmcpComponentsForConnection,
	vmcpComponentStatus,
	vmcpConnectURL,
	vmcpHasUserAllowedConfiguration,
	vmcpInstanceNeedsUserConfiguration,
	vmcpHasMissingCatalogEntry,
	vmcpNeedsAdminConfiguration,
	vmcpNeedsCatalogSync,
	vmcpNeedsUpdate,
	vmcpOutdatedComponents,
	vmcpUpdateConfigurationTargets
} from './utils';
import { describe, expect, it } from 'vitest';

describe('vmcpConnectURL', () => {
	it('only exposes a connection URL after the vMCP is ready', () => {
		const vmcp = createVMCP({ id: 'vmcp1waiting' });
		expect(vmcpConnectURL(vmcp)).toBe('/mcp-connect/vmcp1waiting');
		vmcp.status = { ready: false };
		expect(vmcpConnectURL(vmcp)).toBeUndefined();
		expect(buildConnectAllSnippets(AiClient.Codex, [vmcp], false)[0].value).toBe('');
		vmcp.status = undefined;
		expect(vmcpConnectURL(vmcp)).toBeUndefined();
	});
});

describe('vmcpNeedsAdminConfiguration', () => {
	it('recognizes missing administrator configuration without treating startup waits as configuration gaps', () => {
		const vmcp = createVMCP();
		vmcp.status = {
			ready: false,
			components: [{ name: vmcp.components![0].name, error: 'waiting for component server' }]
		};
		expect(vmcpNeedsAdminConfiguration(vmcp)).toBe(false);
		vmcp.status.components![0].error = 'missing required administrator configuration: API_TOKEN';
		expect(vmcpNeedsAdminConfiguration(vmcp)).toBe(true);
	});
});

function rect(left: number, top: number, width: number, height: number): RectLike {
	return { left, top, width, height, right: left + width, bottom: top + height };
}

function pointsOf(path: string) {
	return path.split(' ').map((command) => {
		const [x, y] = command.slice(1).split(',').map(Number);
		return { x, y };
	});
}

describe('hasVMcpComponentConfiguration', () => {
	it('is false for a remote server with no editable fields', () => {
		expect(
			hasVMcpComponentConfiguration(
				createMCPCatalogEntry({
					id: 'entry-remote',
					name: 'Remote',
					runtime: 'remote',
					manifest: { remoteConfig: { fixedURL: 'https://example.com/mcp' } }
				})
			)
		).toBe(false);
	});

	it('is true when a remote server still has an editable field', () => {
		expect(
			hasVMcpComponentConfiguration(
				createMCPCatalogEntry({
					id: 'entry-remote',
					name: 'Remote',
					runtime: 'remote',
					manifest: {
						remoteConfig: { fixedURL: 'https://example.com/mcp' },
						config: [
							{
								key: 'API_TOKEN',
								name: 'API token',
								description: 'Token',
								required: true,
								sensitive: true,
								value: '',
								usage: 'env'
							}
						]
					}
				})
			)
		).toBe(true);
	});

	it('is true for a hosted server even without configuration fields', () => {
		expect(
			hasVMcpComponentConfiguration(
				createMCPCatalogEntry({ id: 'entry-npx', name: 'Package', runtime: 'npx' })
			)
		).toBe(true);
	});
});

describe('catalogConfigurationFields', () => {
	it('returns the catalog config list', () => {
		const entry = createMCPCatalogEntry({
			id: 'entry-1',
			name: 'Slack',
			manifest: {
				config: [
					{
						key: 'API_TOKEN',
						name: 'API token',
						description: 'Token',
						required: true,
						sensitive: true,
						value: '',
						usage: 'env'
					}
				]
			}
		});

		expect(catalogConfigurationFields(entry)).toEqual([
			expect.objectContaining({ key: 'API_TOKEN', usage: 'env' })
		]);
	});
});

describe('isWorkspaceOwned', () => {
	it('is true for a workspace server', () => {
		expect(
			isWorkspaceOwned(
				createMCPCatalogEntry({ id: 'entry-1', name: 'Slack', powerUserWorkspaceID: 'ws-1' })
			)
		).toBe(true);
	});

	it('is true for a power-user server without a workspace id', () => {
		expect(
			isWorkspaceOwned(
				createMCPCatalogEntry({ id: 'entry-1', name: 'Slack', powerUserID: 'user-1' })
			)
		).toBe(true);
	});

	it('is false for a shared catalog server', () => {
		expect(isWorkspaceOwned(createMCPCatalogEntry({ id: 'entry-1', name: 'Slack' }))).toBe(false);
	});
});

describe('matchesQuery', () => {
	const entry = createMCPCatalogEntry({
		id: 'entry-1',
		name: 'GitHub',
		manifest: { shortDescription: 'Issues and pull requests', description: 'Source forge' }
	});

	it('matches the name regardless of case', () => {
		expect(matchesQuery(entry, 'github')).toBe(true);
		expect(matchesQuery(entry, 'GITHUB')).toBe(true);
	});

	it('matches the short description and the description', () => {
		expect(matchesQuery(entry, 'pull requests')).toBe(true);
		expect(matchesQuery(entry, 'forge')).toBe(true);
	});

	it('does not match unrelated text', () => {
		expect(matchesQuery(entry, 'slack')).toBe(false);
	});
});

describe('queryMatchScore', () => {
	const entry = createMCPCatalogEntry({
		id: 'entry-1',
		name: 'GitHub',
		manifest: { shortDescription: 'Issues and pull requests', description: 'Source forge' }
	});
	const vmcp = createVMCP({
		id: 'vmcp-1',
		displayName: 'Shared Catalog',
		description: 'A shared gateway',
		creatorUserID: 'user-1'
	});
	const owners = new Map([
		[
			'user-1',
			{
				id: 'user-1',
				username: 'alice',
				email: 'alice@example.com',
				displayName: 'Alice Example',
				created: '2026-01-01T00:00:00.000Z',
				role: 0,
				effectiveRole: 0,
				groups: [],
				iconURL: ''
			}
		]
	]);

	it('scores name and displayName matches highest', () => {
		expect(queryMatchScore(entry, 'github')).toBe(2);
		expect(queryMatchScore(vmcp, 'shared')).toBe(2);
	});

	it('scores description and owner matches lower', () => {
		expect(queryMatchScore(entry, 'forge')).toBe(1);
		expect(queryMatchScore(vmcp, 'gateway', owners)).toBe(1);
		expect(queryMatchScore(vmcp, 'alice', owners)).toBe(1);
	});

	it('returns zero for unrelated text', () => {
		expect(queryMatchScore(entry, 'slack')).toBe(0);
	});
});

describe('sortVMcps', () => {
	const zeta = createVMCP({
		id: 'vmcp-z',
		displayName: 'Zeta',
		created: '2020-01-01T00:00:00.000Z',
		components: []
	});
	const alpha = createVMCP(
		{
			id: 'vmcp-a',
			displayName: 'Alpha',
			created: '2024-06-01T00:00:00.000Z'
		},
		[createMCPCatalogEntry({ id: 'entry-1', name: 'GitHub' })]
	);

	it('orders by name ascending, ignoring case', () => {
		expect(
			sortVMcps([zeta, alpha], 'name', undefined, undefined, 'asc').map((vmcp) => vmcp.id)
		).toEqual(['vmcp-a', 'vmcp-z']);
	});

	it('orders by name descending', () => {
		expect(
			sortVMcps([zeta, alpha], 'name', undefined, undefined, 'desc').map((vmcp) => vmcp.id)
		).toEqual(['vmcp-z', 'vmcp-a']);
	});

	it('orders by created date, oldest first when ascending', () => {
		expect(
			sortVMcps([zeta, alpha], 'created', undefined, undefined, 'asc').map((vmcp) => vmcp.id)
		).toEqual(['vmcp-z', 'vmcp-a']);
	});

	it('orders by created date, newest first when descending', () => {
		expect(
			sortVMcps([zeta, alpha], 'created', undefined, undefined, 'desc').map((vmcp) => vmcp.id)
		).toEqual(['vmcp-a', 'vmcp-z']);
	});

	it('orders by component server count, fewest first when ascending', () => {
		expect(
			sortVMcps([zeta, alpha], 'componentServers', undefined, undefined, 'asc').map(
				(vmcp) => vmcp.id
			)
		).toEqual(['vmcp-z', 'vmcp-a']);
	});

	it('orders by component server count, largest first when descending', () => {
		expect(
			sortVMcps([zeta, alpha], 'componentServers', undefined, undefined, 'desc').map(
				(vmcp) => vmcp.id
			)
		).toEqual(['vmcp-a', 'vmcp-z']);
	});
});

describe('filterVMcps', () => {
	const shared = createVMCP({
		id: 'vmcp-shared',
		displayName: 'Shared Catalog',
		userID: undefined
	});
	const personal = createVMCP({
		id: 'vmcp-personal',
		displayName: 'Personal Workspace',
		userID: 'user-1'
	});
	const owners = new Map([
		[
			'user-1',
			{
				id: 'user-1',
				username: 'alice',
				email: 'alice@example.com',
				created: '2026-01-01T00:00:00.000Z',
				role: 0,
				effectiveRole: 0,
				groups: [],
				iconURL: ''
			}
		]
	]);

	it('filters by creator', () => {
		const alice = createVMCP({
			id: 'vmcp-alice',
			displayName: 'Alice vMCP',
			creatorUserID: 'user-1'
		});
		const bob = createVMCP({ id: 'vmcp-bob', displayName: 'Bob vMCP', creatorUserID: 'user-2' });
		expect(
			filterVMcps([alice, bob], { creators: 'user-2' }, owners).map((vmcp) => vmcp.id)
		).toEqual(['vmcp-bob']);
	});

	it('finds shared vMCPs without a userID by display name', () => {
		expect(
			filterVMcps([shared, personal], { query: 'shared' }, owners).map((vmcp) => vmcp.id)
		).toEqual(['vmcp-shared']);
	});

	it('filters by connection status for the current user', () => {
		const connected = createVMCP({ id: 'vmcp-connected', displayName: 'Connected vMCP' });
		const disconnected = createVMCP({ id: 'vmcp-disconnected', displayName: 'Disconnected vMCP' });
		const instances = [
			{
				id: 'vmcpi-1',
				vmcpID: 'vmcp-connected',
				userID: 'user-1',
				created: '2026-01-01T00:00:00.000Z'
			}
		];

		expect(
			filterVMcps([connected, disconnected], { status: 'connected' }, owners, {
				instances,
				userId: 'user-1'
			}).map((vmcp) => vmcp.id)
		).toEqual(['vmcp-connected']);
		expect(
			filterVMcps([connected, disconnected], { status: 'not-connected' }, owners, {
				instances,
				userId: 'user-1'
			}).map((vmcp) => vmcp.id)
		).toEqual(['vmcp-disconnected']);
	});

	it('filters by update and configuration status', () => {
		const needsUpdate = createVMCP({ id: 'vmcp-update', displayName: 'Needs Update' });
		needsUpdate.status = { components: [{ name: 'GitHub', needsUpdate: true }] };
		const notConfigured = createVMCP({ id: 'vmcp-config', displayName: 'Not Configured' });
		const instances = [
			{
				id: 'vmcpi-1',
				vmcpID: 'vmcp-config',
				userID: 'user-1',
				created: '2026-01-01T00:00:00.000Z',
				status: { missingRequiredConfiguration: ['component.API_TOKEN'] }
			}
		];

		expect(
			filterVMcps([needsUpdate, notConfigured], { status: 'needs-update' }, owners, {
				instances,
				userId: 'user-1'
			}).map((vmcp) => vmcp.id)
		).toEqual(['vmcp-update']);
		expect(
			filterVMcps([needsUpdate, notConfigured], { status: 'not-configured' }, owners, {
				instances,
				userId: 'user-1'
			}).map((vmcp) => vmcp.id)
		).toEqual(['vmcp-config']);
	});

	it('safely handles owners without username or email', () => {
		const incompleteOwners = new Map([
			[
				'user-1',
				{
					id: 'user-1',
					username: undefined as unknown as string,
					email: undefined as unknown as string,
					created: '2026-01-01T00:00:00.000Z',
					role: 0,
					effectiveRole: 0,
					groups: [],
					iconURL: ''
				}
			]
		]);

		expect(() =>
			filterVMcps([shared, personal], { query: 'shared' }, incompleteOwners).map((vmcp) => vmcp.id)
		).not.toThrow();
		expect(
			filterVMcps([shared, personal], { query: 'shared' }, incompleteOwners).map((vmcp) => vmcp.id)
		).toEqual(['vmcp-shared']);
	});
});

describe('vMCP filter options', () => {
	const github = createMCPCatalogEntry({ id: 'entry-github', name: 'GitHub' });
	const first = createVMCP(
		{
			id: 'vmcp-a',
			displayName: 'Alpha',
			userID: 'user-1'
		},
		[github]
	);
	const second = createVMCP({ id: 'vmcp-b', displayName: 'Bravo' }, [github]);

	it('lists component servers without duplicates', () => {
		expect(
			buildVMcpComponentFilterOptions([first, second], (id) =>
				id === 'entry-github' ? 'GitHub' : undefined
			)
		).toEqual([{ id: 'entry-github', label: 'GitHub' }]);
	});
});

describe('sortMcpServers', () => {
	const zeta = createMCPCatalogEntry({
		id: 'entry-z',
		name: 'Zeta',
		created: '2020-01-01T00:00:00.000Z'
	});
	const alpha = createMCPCatalogEntry({
		id: 'entry-a',
		name: 'Alpha',
		created: '2024-06-01T00:00:00.000Z'
	});

	it('orders alphabetically A-Z, ignoring case', () => {
		expect(sortMcpServers([zeta, alpha], 'nameAsc').map((entry) => entry.id)).toEqual([
			'entry-a',
			'entry-z'
		]);
	});

	it('orders alphabetically Z-A, ignoring case', () => {
		expect(sortMcpServers([zeta, alpha], 'nameDesc').map((entry) => entry.id)).toEqual([
			'entry-z',
			'entry-a'
		]);
	});

	it('orders by created date, newest first', () => {
		expect(sortMcpServers([zeta, alpha], 'created').map((entry) => entry.id)).toEqual([
			'entry-a',
			'entry-z'
		]);
	});

	it('orders by hardcoded catalog popularity, then name', () => {
		const gmail = createMCPCatalogEntry({ id: 'entry-gmail', name: 'Gmail' });
		const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack Workspace' });
		const obscure = createMCPCatalogEntry({ id: 'entry-obscure', name: 'Obscure Tool' });

		expect(sortMcpServers([obscure, slack, gmail], 'popularity').map((entry) => entry.id)).toEqual([
			'entry-gmail',
			'entry-slack',
			'entry-obscure'
		]);
	});
});

describe('filterMcpServersByCategories', () => {
	const github = createMCPCatalogEntry({
		id: 'entry-github',
		name: 'GitHub',
		manifest: { metadata: { categories: 'devtools,source-control' } }
	});
	const slack = createMCPCatalogEntry({
		id: 'entry-slack',
		name: 'Slack',
		manifest: { metadata: { categories: 'communication' } }
	});
	const uncategorized = createMCPCatalogEntry({ id: 'entry-plain', name: 'Plain' });

	it('returns every entry when no categories are selected', () => {
		expect(
			filterMcpServersByCategories([github, slack, uncategorized], '').map((entry) => entry.id)
		).toEqual(['entry-github', 'entry-slack', 'entry-plain']);
	});

	it('keeps servers that match any selected category', () => {
		expect(
			filterMcpServersByCategories([github, slack, uncategorized], 'devtools,communication').map(
				(entry) => entry.id
			)
		).toEqual(['entry-github', 'entry-slack']);
	});
});

describe('buildMcpServerFilterOptions', () => {
	it('lists unique categories in alphabetical order', () => {
		const github = createMCPCatalogEntry({
			id: 'entry-github',
			name: 'GitHub',
			manifest: { metadata: { categories: 'source-control,devtools' } }
		});
		const gitlab = createMCPCatalogEntry({
			id: 'entry-gitlab',
			name: 'GitLab',
			manifest: { metadata: { categories: 'devtools' } }
		});

		expect(buildMcpServerFilterOptions([github, gitlab])).toEqual([
			{ id: 'devtools', label: 'devtools' },
			{ id: 'source-control', label: 'source-control' }
		]);
	});
});

describe('distanceToRect', () => {
	it('is zero inside the rect', () => {
		expect(distanceToRect(rect(0, 0, 100, 100), { x: 50, y: 50 })).toBe(0);
	});

	it('measures to the nearest edge', () => {
		expect(distanceToRect(rect(0, 0, 100, 100), { x: 130, y: 50 })).toBe(30);
	});

	it('measures diagonally past a corner', () => {
		expect(distanceToRect(rect(0, 0, 100, 100), { x: 130, y: 140 })).toBeCloseTo(50);
	});
});

describe('borderAnchor', () => {
	it('lands on the right edge when pulled sideways', () => {
		expect(borderAnchor(rect(0, 0, 100, 100), { x: 400, y: 50 })).toEqual({ x: 100, y: 50 });
	});

	it('lands on the top edge when pulled upward', () => {
		expect(borderAnchor(rect(0, 0, 100, 100), { x: 50, y: -400 })).toEqual({ x: 50, y: 0 });
	});

	it('stays at the center when the point is the center', () => {
		expect(borderAnchor(rect(0, 0, 100, 100), { x: 50, y: 50 })).toEqual({ x: 50, y: 50 });
	});
});

describe('buildWirePath', () => {
	it('pins both ends to the anchors regardless of phase', () => {
		const from = { x: 100, y: 200 };
		const to = { x: 500, y: 320 };

		for (const phase of [0, 1.4, 3.9]) {
			const points = pointsOf(buildWirePath(from, to, phase));
			expect(points.at(0)).toEqual(from);
			expect(points.at(-1)).toEqual(to);
		}
	});

	it('bows away from the straight line at the midpoint', () => {
		const points = pointsOf(buildWirePath({ x: 0, y: 0 }, { x: 400, y: 0 }));
		const midpoint = points[Math.floor(points.length / 2)];

		expect(Math.abs(midpoint.y)).toBeGreaterThan(10);
	});

	it('collapses to a single move for coincident points', () => {
		expect(buildWirePath({ x: 10, y: 10 }, { x: 10, y: 10 })).toBe('M10.0,10.0');
	});
});

describe('joinComponentLabels', () => {
	it('joins trimmed titles with a comma', () => {
		expect(joinComponentLabels([' Slack ', '', 'GitHub'])).toBe('Slack, GitHub');
	});
});

describe('isJoinedComponentLabel', () => {
	it('matches a single component title', () => {
		expect(isJoinedComponentLabel('Slack', ['Slack'])).toBe(true);
	});

	it('matches a truncated description to the length cap', () => {
		const parts = ['a'.repeat(100), 'b'.repeat(100)];
		const truncated = joinComponentLabels(parts).slice(0, SHORT_DESCRIPTION_MAX_LENGTH);
		expect(isJoinedComponentLabel(truncated, parts, SHORT_DESCRIPTION_MAX_LENGTH)).toBe(true);
	});

	it('rejects a custom title', () => {
		expect(isJoinedComponentLabel('My Gateway', ['Slack'])).toBe(false);
	});
});

describe('appendComponentLabel', () => {
	it('appends when the current value is the joined existing titles', () => {
		expect(appendComponentLabel('Slack', ['Slack'], 'GitHub')).toBe('Slack, GitHub');
	});

	it('leaves a custom title unchanged', () => {
		expect(appendComponentLabel('Ops Gateway', ['Slack'], 'GitHub')).toBe('Ops Gateway');
	});

	it('truncates descriptions at 160 characters', () => {
		const existing = 'a'.repeat(100);
		const added = 'b'.repeat(100);
		const next = appendComponentLabel(existing, [existing], added, SHORT_DESCRIPTION_MAX_LENGTH);
		expect(next).toHaveLength(SHORT_DESCRIPTION_MAX_LENGTH);
		expect(next?.startsWith(existing)).toBe(true);
	});
});

describe('vmcpNeedsUpdate', () => {
	it('detects when any vMCP component needs an update', () => {
		const vmcp = createVMCP({ id: 'vmcp-1' });
		expect(vmcpNeedsUpdate(vmcp)).toBe(false);
		vmcp.status = {
			components: [
				{ name: 'slack', needsUpdate: false },
				{ name: 'github', needsUpdate: true }
			]
		};
		expect(vmcpNeedsUpdate(vmcp)).toBe(true);
	});
});

describe('vmcpHasUserAllowedConfiguration', () => {
	it('is true when a component has a user-allowed policy', () => {
		const vmcp = createVMCP({ id: 'vmcp-1' });
		expect(vmcpHasUserAllowedConfiguration(vmcp)).toBe(false);
		vmcp.components![0].configuration = [{ key: 'API_TOKEN', policy: 'userAllowed' }];
		expect(vmcpHasUserAllowedConfiguration(vmcp)).toBe(true);
	});
});

describe('vmcpComponentForConnection', () => {
	function hostnameVMcp(remoteConfig: { hostname?: string; fixedURL?: string }) {
		const vmcp = createVMCP({ id: 'vmcp-hostname' });
		vmcp.components![0].catalogEntry.manifest.runtime = 'remote';
		vmcp.components![0].catalogEntry.manifest.remoteConfig = remoteConfig;
		return vmcp;
	}

	it('asks each connection for the URL of a hostname-constrained remote', () => {
		const vmcp = hostnameVMcp({ hostname: 'gitmcp.io' });
		expect(vmcpHasUserAllowedConfiguration(vmcp)).toBe(true);

		const component = vmcpComponentForConnection(vmcp.components![0]);
		expect(component.configuration).toEqual([{ key: '__url', policy: 'userAllowed' }]);
		expect(component.catalogEntry.manifest.config).toEqual([
			expect.objectContaining({
				key: '__url',
				name: 'Server URL',
				description: 'URL must have hostname gitmcp.io',
				usage: 'interpolated',
				required: true
			})
		]);
		// The vMCP itself is unchanged, so saving it never stores the connection's field.
		expect(vmcp.components![0].configuration).toBeUndefined();

		// A component that already carries the field is not given a second one.
		expect(vmcpComponentForConnection(component)).toEqual(component);
	});

	it('asks only for the URLs the backend lists for the connection', () => {
		const vmcp = hostnameVMcp({ hostname: 'gitmcp.io' });
		const id = vmcp.components![0].id!;

		// A migrated connection that retains a fixed URL is not asked for one.
		vmcp.connectionURLComponents = [];
		expect(vmcpHasUserAllowedConfiguration(vmcp)).toBe(false);
		expect(vmcpComponentsForConnection(vmcp)[0]).toBe(vmcp.components![0]);

		vmcp.connectionURLComponents = [id];
		expect(vmcpComponentsForConnection(vmcp)[0].configuration).toEqual([
			{ key: '__url', policy: 'userAllowed' }
		]);
	});

	it('leaves remotes with a fixed URL unchanged', () => {
		const vmcp = hostnameVMcp({ hostname: 'gitmcp.io', fixedURL: 'https://gitmcp.io/docs' });
		expect(vmcpHasUserAllowedConfiguration(vmcp)).toBe(false);
		expect(vmcpComponentForConnection(vmcp.components![0])).toBe(vmcp.components![0]);
	});
});

describe('vmcpInstanceNeedsUserConfiguration', () => {
	it('is true when the instance is missing required configuration', () => {
		expect(vmcpInstanceNeedsUserConfiguration()).toBe(false);
		expect(
			vmcpInstanceNeedsUserConfiguration({
				id: 'vmcpi-1',
				vmcpID: 'vmcp-1',
				userID: 'user-1',
				created: '2026-01-01T00:00:00Z',
				status: { missingRequiredConfiguration: ['component-1.API_TOKEN'] }
			})
		).toBe(true);
	});
});

describe('vmcpOutdatedComponents', () => {
	it('returns outdated components and diff targets from catalog entries', () => {
		const entry = createMCPCatalogEntry({ id: 'entry-1', name: 'GitHub' });
		const vmcp = createVMCP(
			{
				status: {
					components: [{ name: 'GitHub', needsUpdate: true }]
				}
			},
			[entry]
		);
		const updatedEntry = createMCPCatalogEntry({
			id: 'entry-1',
			name: 'GitHub',
			manifest: { repoURL: 'https://github.com/example/updated' }
		});

		expect(vmcpOutdatedComponents(vmcp)).toHaveLength(1);
		expect(vmcpComponentDiffServers(vmcp.components![0], updatedEntry)).toMatchObject({
			fromServer: {
				id: 'entry-1',
				manifest: { name: 'GitHub', runtime: 'npx' }
			},
			toServer: {
				id: 'entry-1',
				manifest: { name: 'GitHub', repoURL: 'https://github.com/example/updated' }
			}
		});
	});

	it('omits tool previews and informational fields from the diff', () => {
		const informational = {
			metadata: { categories: 'Developer Tools' },
			shortDescription: 'Short description',
			description: 'Description',
			icon: 'https://example.com/icon.png',
			upgradeNote: 'Read before upgrading.',
			minObotVersion: 'v0.27.0',
			maxObotVersion: 'v0.30.0'
		};
		const entry = createMCPCatalogEntry({ id: 'entry-1', name: 'GitHub', manifest: informational });
		const vmcp = createVMCP({}, [entry]);
		const updatedEntry = createMCPCatalogEntry({
			id: 'entry-1',
			name: 'GitHub',
			manifest: {
				metadata: { categories: 'Productivity' },
				shortDescription: 'Updated short description',
				description: 'Updated description',
				icon: 'https://example.com/updated.png',
				upgradeNote: 'Updated upgrade note.',
				minObotVersion: 'v0.28.0',
				maxObotVersion: 'v0.31.0',
				repoURL: 'https://github.com/example/updated',
				toolPreview: [{ id: 'echo', name: 'echo', description: 'Echo input' }]
			}
		});

		const { fromServer, toServer } = vmcpComponentDiffServers(vmcp.components![0], updatedEntry);

		for (const field of [...Object.keys(informational), 'toolPreview']) {
			expect(fromServer?.manifest).not.toHaveProperty(field);
			expect(toServer?.manifest).not.toHaveProperty(field);
		}
		expect(toServer?.manifest.repoURL).toBe('https://github.com/example/updated');
		expect(updatedEntry.manifest.toolPreview).toHaveLength(1);
		expect(updatedEntry.manifest.description).toBe('Updated description');
		expect(vmcp.components![0].catalogEntry.manifest.icon).toBe(informational.icon);
	});

	it('diffs from the snapshot migrated connections retain for a current component', () => {
		const entry = createMCPCatalogEntry({
			id: 'entry-1',
			name: 'GitHub',
			manifest: { npxConfig: { package: '@example/github@2.0.0' } }
		});
		const connectionSnapshot = {
			manifest: {
				...entry.manifest,
				npxConfig: { package: '@example/github@1.0.0' }
			}
		};
		const vmcp = createVMCP(
			{
				status: {
					components: [{ name: 'GitHub', needsUpdate: true, connectionSnapshot }]
				}
			},
			[entry]
		);

		const component = vmcp.components![0];
		const { fromServer, toServer } = vmcpComponentDiffServers(
			component,
			entry,
			vmcpComponentStatus(vmcp, component)
		);

		expect(vmcpOutdatedComponents(vmcp)).toEqual([component]);
		expect(fromServer?.manifest.npxConfig?.package).toBe('@example/github@1.0.0');
		expect(toServer?.manifest.npxConfig?.package).toBe('@example/github@2.0.0');
		expect(
			vmcpComponentDiffServers(component, entry, { name: 'GitHub', needsUpdate: true }).fromServer
				?.manifest.npxConfig?.package
		).toBe('@example/github@2.0.0');
	});
});

describe('tunnel assignments in the update diff', () => {
	const remoteEntry = (tunnelName?: string) =>
		createMCPCatalogEntry({
			id: 'entry-1',
			name: 'Inventory',
			manifest: {
				runtime: 'remote',
				remoteConfig: { fixedURL: 'https://1.1.1.1/mcp', ...(tunnelName ? { tunnelName } : {}) }
			}
		});

	it('shows the tunnel an administrator assigned, which the entry does not include', () => {
		const vmcp = createVMCP({}, [remoteEntry()]);
		const status = { name: 'Inventory', needsUpdate: true, updateTunnelName: 'mt1office' };

		const { fromServer, toServer } = vmcpComponentDiffServers(
			vmcp.components![0],
			remoteEntry(),
			status
		);

		expect(fromServer?.manifest.remoteConfig?.tunnelName).toBeUndefined();
		expect(toServer?.manifest.remoteConfig?.tunnelName).toBe('mt1office');
	});

	it('keeps an adopted tunnel when the entry changes for another reason', () => {
		const vmcp = createVMCP({}, [remoteEntry('mt1office')]);
		const updated = remoteEntry();
		updated.manifest.description = 'Updated';
		const status = { name: 'Inventory', needsUpdate: true, updateTunnelName: 'mt1office' };

		const { fromServer, toServer } = vmcpComponentDiffServers(vmcp.components![0], updated, status);

		expect(fromServer?.manifest.remoteConfig?.tunnelName).toBe('mt1office');
		expect(toServer?.manifest.remoteConfig?.tunnelName).toBe('mt1office');
	});

	it('shows a cleared assignment removing the tunnel', () => {
		const vmcp = createVMCP({}, [remoteEntry('mt1office')]);
		const status = { name: 'Inventory', needsUpdate: true, updateTunnelName: '' };

		const { toServer } = vmcpComponentDiffServers(vmcp.components![0], remoteEntry(), status);

		expect(toServer?.manifest.remoteConfig).not.toHaveProperty('tunnelName');
	});

	it('lists components whose tunnel assignment cannot be adopted', () => {
		const vmcp = createVMCP({
			status: {
				components: [
					{ name: 'Inventory', tunnelAssignmentError: 'tunnel "mt1office" does not allow the URL' },
					{ name: 'Other' }
				]
			}
		});

		expect(vmcpTunnelAssignmentErrors(vmcp)).toEqual([
			{ name: 'Inventory', error: 'tunnel "mt1office" does not allow the URL' }
		]);
	});
});

describe('vmcpUpdateConfigurationTargets', () => {
	it('uses the latest catalog entry when an outdated component has configuration', () => {
		const snapshot = createMCPCatalogEntry({ id: 'entry-1', name: 'GitHub' });
		const latest = createMCPCatalogEntry({
			id: 'entry-1',
			name: 'GitHub',
			manifest: {
				config: [
					{
						key: 'API_TOKEN',
						name: 'API token',
						description: 'Token',
						required: true,
						sensitive: true,
						value: '',
						usage: 'env'
					}
				]
			}
		});
		const vmcp = createVMCP(
			{
				status: {
					components: [{ name: 'GitHub', needsUpdate: true }]
				}
			},
			[snapshot]
		);

		expect(vmcpUpdateConfigurationTargets(vmcp, [latest])).toEqual([
			{ component: vmcp.components![0], entry: latest }
		]);
		expect(vmcpUpdateConfigurationTargets(vmcp, [snapshot])).toEqual([]);
		expect(vmcpUpdateConfigurationTargets(vmcp, [])).toEqual([]);
	});

	it('skips components whose update only releases older connection snapshots', () => {
		const entry = createMCPCatalogEntry({
			id: 'entry-1',
			name: 'GitHub',
			manifest: {
				config: [
					{
						key: 'API_TOKEN',
						name: 'API token',
						description: 'Token',
						required: true,
						sensitive: true,
						value: '',
						usage: 'env'
					}
				]
			}
		});
		const vmcp = createVMCP(
			{
				status: {
					components: [
						{
							name: 'GitHub',
							needsUpdate: true,
							connectionSnapshot: { manifest: entry.manifest }
						}
					]
				}
			},
			[entry]
		);

		expect(vmcpUpdateConfigurationTargets(vmcp, [entry])).toEqual([]);
	});
});

describe('configurationForSnapshotUpdate', () => {
	function snapshotComponent(
		config: Array<{
			key: string;
			required?: boolean;
			value?: string;
			secretBinding?: { name: string; key: string };
		}>,
		configuration: Array<{
			key: string;
			policy?: 'prohibited' | 'fixed' | 'userAllowed';
			value?: string;
			secretBinding?: { name: string; key: string };
		}>
	) {
		const entry = createMCPCatalogEntry({
			id: 'entry-1',
			name: 'Everything',
			manifest: {
				config: config.map((field) => ({
					key: field.key,
					name: field.key,
					description: field.key,
					required: field.required ?? false,
					sensitive: false,
					value: field.value ?? '',
					usage: 'env' as const,
					...(field.secretBinding ? { secretBinding: field.secretBinding } : {})
				}))
			}
		});
		return createVMCPComponent(entry, { configuration });
	}

	it('keeps required snapshot keys omitted from the latest catalog payload', () => {
		const component = snapshotComponent(
			[{ key: 'TEST_KEY_B', required: true }],
			[{ key: 'TEST_KEY_B', policy: 'fixed', value: '******' }]
		);

		expect(
			configurationForSnapshotUpdate(component, [{ key: 'API_TOKEN', policy: 'userAllowed' }])
		).toEqual([
			{ key: 'API_TOKEN', policy: 'userAllowed' },
			{ key: 'TEST_KEY_B', policy: 'fixed' }
		]);
	});

	it('keeps secret bindings for omitted required snapshot keys', () => {
		const secretBinding = { name: 'credentials', key: 'api-token' };
		const component = snapshotComponent(
			[{ key: 'API_TOKEN', required: true }],
			[{ key: 'API_TOKEN', policy: 'fixed', secretBinding }]
		);

		expect(configurationForSnapshotUpdate(component, [])).toEqual([
			{ key: 'API_TOKEN', policy: 'fixed', secretBinding }
		]);
	});

	it('does not keep keys already present, optional, or catalog-supplied', () => {
		const component = snapshotComponent(
			[
				{ key: 'TOKEN', required: true },
				{ key: 'OPTIONAL' },
				{ key: 'STATIC', required: true, value: 'catalog' },
				{ key: 'BOUND', required: true, secretBinding: { name: 'config', key: 'token' } }
			],
			[
				{ key: 'TOKEN', policy: 'fixed', value: 'secret' },
				{ key: 'OPTIONAL', policy: 'prohibited' },
				{ key: 'STATIC', policy: 'prohibited' },
				{ key: 'BOUND', policy: 'userAllowed' },
				{ key: 'GONE', policy: 'fixed', value: 'stale' }
			]
		);

		expect(
			configurationForSnapshotUpdate(component, [{ key: 'TOKEN', policy: 'userAllowed' }])
		).toEqual([{ key: 'TOKEN', policy: 'userAllowed' }]);
	});
});

describe('configurationRetainingOmittedRequired', () => {
	function seeded(config: Parameters<typeof createMCPCatalogEntry>[0]['manifest']) {
		return catalogEntryToVMCPComponent(
			createMCPCatalogEntry({
				id: 'entry-1',
				name: 'Regional',
				manifest: config
			})
		);
	}

	it('keeps policies and catalog values for required fields the dialog omits', () => {
		const component = seeded({
			config: [
				{
					key: 'API_TOKEN',
					name: 'API token',
					description: 'Token',
					required: true,
					sensitive: true,
					value: '',
					usage: 'env'
				},
				{
					key: 'REGION',
					name: 'Region',
					description: 'Deployment region',
					required: true,
					sensitive: false,
					value: 'us-east-1',
					usage: 'env'
				}
			]
		});

		expect(
			configurationRetainingOmittedRequired(component, [
				{ key: 'API_TOKEN', policy: 'userAllowed' }
			])
		).toEqual([
			{ key: 'API_TOKEN', policy: 'userAllowed' },
			{ key: 'REGION', policy: 'fixed', value: 'us-east-1' }
		]);
	});

	it('drops redacted secret placeholders while retaining the required policy', () => {
		const component = seeded({
			config: [
				{
					key: 'SECRET',
					name: 'Secret',
					description: 'Secret',
					required: true,
					sensitive: true,
					value: '******',
					usage: 'env'
				},
				{
					key: 'OPTIONAL',
					name: 'Optional',
					description: 'Optional',
					required: false,
					sensitive: false,
					value: 'kept-out',
					usage: 'env'
				},
				{
					key: 'STATIC',
					name: 'Static',
					description: 'Static',
					required: true,
					sensitive: false,
					static: true,
					value: 'catalog',
					usage: 'env'
				},
				{
					key: 'BOUND',
					name: 'Bound',
					description: 'Bound',
					required: true,
					sensitive: true,
					value: '',
					usage: 'env',
					secretBinding: { name: 'config', key: 'token' }
				}
			]
		});
		component.configuration = [
			{ key: 'SECRET', policy: 'fixed', value: '******' },
			{ key: 'BOUND', policy: 'fixed', value: 'do-not-copy' }
		];

		expect(configurationRetainingOmittedRequired(component, [])).toEqual([
			{ key: 'SECRET', policy: 'fixed' }
		]);
	});

	it('keeps a user-allowed policy without copying a catalog value onto it', () => {
		const component = seeded({
			config: [
				{
					key: 'REGION',
					name: 'Region',
					description: 'Deployment region',
					required: true,
					sensitive: false,
					value: 'us-east-1',
					usage: 'env'
				}
			]
		});
		component.configuration = [{ key: 'REGION', policy: 'userAllowed' }];

		expect(configurationRetainingOmittedRequired(component, [])).toEqual([
			{ key: 'REGION', policy: 'userAllowed' }
		]);
	});
});

describe('configurationWithRevealedValues', () => {
	it('fills fixed policies from revealed secrets', () => {
		expect(
			configurationWithRevealedValues(
				[
					{ key: 'API_TOKEN', policy: 'fixed', value: '******' },
					{ key: 'REGION', policy: 'userAllowed' }
				],
				{ API_TOKEN: 'secret' }
			)
		).toEqual([
			{ key: 'API_TOKEN', policy: 'fixed', value: 'secret' },
			{ key: 'REGION', policy: 'userAllowed' }
		]);
	});

	it('leaves a fixed secret binding without a stored value', () => {
		expect(
			configurationWithRevealedValues(
				[
					{
						key: 'API_TOKEN',
						policy: 'fixed',
						secretBinding: { name: 'gitlab-secret', key: 'gitlab_key' }
					}
				],
				{ API_TOKEN: 'secret' }
			)
		).toEqual([
			{
				key: 'API_TOKEN',
				policy: 'fixed',
				secretBinding: { name: 'gitlab-secret', key: 'gitlab_key' }
			}
		]);
	});
});

describe('vmcpNeedsCatalogSync', () => {
	const connectionSnapshot = { manifest: { name: 'GitHub', runtime: 'npx' as const } };

	it('is false when outdated components only hold older connection snapshots', () => {
		const vmcp = createVMCP({
			status: {
				components: [
					{ name: 'GitHub', needsUpdate: true, connectionSnapshot },
					{ name: 'Jira', needsUpdate: false }
				]
			}
		});
		expect(vmcpNeedsCatalogSync(vmcp)).toBe(false);
	});

	it('is true when a component catalog entry is missing', () => {
		const vmcp = createVMCP({
			status: {
				components: [
					{ name: 'GitHub', needsUpdate: true, connectionSnapshot },
					{ name: 'Jira', sourceMissing: true }
				]
			}
		});
		expect(vmcpNeedsCatalogSync(vmcp)).toBe(true);
	});

	it('is true when a component is behind its catalog entry', () => {
		const vmcp = createVMCP({
			status: {
				components: [
					{ name: 'GitHub', needsUpdate: true, connectionSnapshot },
					{ name: 'Jira', needsUpdate: true }
				]
			}
		});
		expect(vmcpNeedsCatalogSync(vmcp)).toBe(true);
	});
});

describe('vmcpHasMissingCatalogEntry', () => {
	it('reports a component whose catalog entry is missing', () => {
		expect(
			vmcpHasMissingCatalogEntry(
				createVMCP({ status: { components: [{ name: 'Jira', sourceMissing: true }] } })
			)
		).toBe(true);
		expect(
			vmcpHasMissingCatalogEntry(
				createVMCP({ status: { components: [{ name: 'Jira', needsUpdate: true }] } })
			)
		).toBe(false);
	});
});
