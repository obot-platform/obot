import { page as appPage } from '$app/state';
import {
	finishVMcpCreateHandoff,
	queueToolSetupForCreatedVMcp
} from '$lib/runes/vmcps/vmcpToolFlow.svelte';
import {
	Group,
	UserService,
	type MCPCatalogEntry,
	type ToolOverride,
	type VMCP,
	type VMCPInstance,
	type VMCPManifest
} from '$lib/services';
import { catalogEntryToVMCPComponent } from '$lib/services/vmcps/utils';
import { mcpServersAndEntries, responsive, vmcpInstances } from '$lib/stores';
import { createMCPCatalogEntry, createVMCP, createVMCPComponent } from '../../../tests/helpers/mcp';
import { createMockProfile, preparePageData } from '../../../tests/helpers/pageData';
import { getProfileResponse, getVersionResponse } from '../../../tests/mocks/data';
import { worker } from '../../../tests/mocks/worker';
import VMcpDesigner from './VMcpDesigner.svelte';
import { http, HttpResponse } from 'msw';
import { tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page, userEvent } from 'vitest/browser';

vi.mock('$app/state', async (importOriginal) => {
	const actual = await importOriginal<typeof import('$app/state')>();
	const { createAppState } = await import('../../../tests/helpers/navigation.svelte');
	return createAppState(actual);
});

vi.mock('$app/navigation', async () => {
	const { applyTestGoto } = await import('../../../tests/helpers/navigation.svelte');
	return {
		goto: (url: string | URL) => applyTestGoto(url),
		invalidate: vi.fn(),
		invalidateAll: vi.fn(),
		preloadCode: vi.fn(),
		preloadData: vi.fn(),
		beforeNavigate: vi.fn(),
		afterNavigate: vi.fn(),
		onNavigate: vi.fn(),
		pushState: vi.fn(),
		replaceState: vi.fn(),
		disableScrollHandling: vi.fn()
	};
});

const componentEntry = createMCPCatalogEntry({
	id: 'entry-github',
	name: 'GitHub',
	manifest: {
		toolPreview: [
			{ id: 'create_issue', name: 'create_issue', description: 'Create an issue' },
			{ id: 'list_issues', name: 'list_issues', description: 'List issues' }
		]
	}
});

function unconfiguredSalesforceEntry() {
	return createMCPCatalogEntry({
		id: 'entry-salesforce',
		name: 'Salesforce',
		runtime: 'remote',
		manifest: {
			remoteConfig: {
				fixedURL: 'https://api.salesforce.com/platform/mcp/v1/platform/sobject-all',
				staticOAuthRequired: true
			}
		}
	});
}

const toolOverrides: ToolOverride[] = [
	{ name: 'create_issue', description: 'Create an issue', enabled: true },
	{ name: 'list_issues', description: 'List issues', enabled: false }
];

function createIssueTrackerVMcp(overrides?: ToolOverride[]) {
	return createVMCP(
		{
			id: 'vmcp-1',
			displayName: 'Issue Tracker vMCP',
			components: [
				{
					id: `component-${componentEntry.id}`,
					name: componentEntry.manifest.name ?? componentEntry.id,
					mcpCatalogID: 'default',
					mcpServerCatalogEntryID: componentEntry.id,
					catalogEntry: { manifest: componentEntry.manifest },
					toolPrefix: 'github_',
					...(overrides ? { toolOverrides: overrides } : {})
				}
			]
		},
		[componentEntry]
	);
}

function withExplicitToolGrant(vmcp: VMCP, toolNames: string[]) {
	vmcp.profiles = [
		{
			name: 'Engineering',
			subjects: [{ type: 'selector', id: '*' }],
			vmcpPermissions: {
				allowedComponents: {
					[`component-${componentEntry.id}`]: { allowedTools: toolNames }
				}
			}
		}
	];
	return vmcp;
}

async function renderDesigner(
	entries: MCPCatalogEntry[],
	vmcp?: VMCP,
	options?: {
		groups?: string[];
		instances?: VMCPInstance[];
		onBack?: () => void;
		kubernetes?: boolean;
	}
) {
	localStorage.setItem('@obot/seen-vmcp-introduction', new Date().toISOString());
	mcpServersAndEntries.current = {
		entries,
		servers: [],
		userInstances: [],
		userConfiguredServers: [],
		loading: false,
		lastFetched: null,
		isInitialized: true
	};
	await preparePageData({
		profile: createMockProfile(options?.groups ?? [Group.ADMIN]),
		version: options?.kubernetes ? { ...getVersionResponse, engine: 'kubernetes' } : undefined
	});
	vmcpInstances.current = { items: options?.instances ?? [], loading: false };
	return render(VMcpDesigner, {
		...(vmcp ? { vmcp } : {}),
		...(options?.onBack ? { onBack: options.onBack } : {}),
		usersMap: new Map()
	});
}

function componentBlock() {
	return page.getByRole('button', { name: componentEntry.manifest.name!, exact: true });
}

async function chooseModifyTools() {
	await expect.element(page.getByRole('button', { name: 'Modify Tools' })).toBeVisible();
	await page.getByRole('button', { name: 'Modify Tools' }).click();
}

function mockUpdateVMcp(vmcp: VMCP, onUpdate: (manifest: unknown) => void) {
	worker.use(
		http.get(`/api/vmcps/${vmcp.id}`, () => HttpResponse.json(vmcp)),
		http.put(`/api/vmcps/${vmcp.id}`, async ({ request }) => {
			const manifest = (await request.json()) as VMCPManifest;
			onUpdate(manifest);
			return HttpResponse.json({ ...vmcp, ...manifest });
		})
	);
}

function componentsFrom(manifest: unknown) {
	return (manifest as VMCPManifest).components ?? [];
}

function mockEntryDetails(entry: MCPCatalogEntry) {
	const listServers = vi.fn();
	worker.use(
		http.get(`/api/mcp-catalogs/default/entries/${entry.id}`, () => HttpResponse.json(entry)),
		http.get(`/api/mcp-catalogs/default/entries/${entry.id}/servers`, () => {
			listServers();
			return HttpResponse.json({ items: [] });
		})
	);
	return listServers;
}

function panelCard(name: string) {
	return page.getByRole('button', { name: new RegExp(`View ${name} details`) });
}

type ViewTab = 'Designer' | 'Profiles' | 'Inspector';

async function expectViewTabs(visible: ViewTab[]) {
	for (const name of ['Designer', 'Profiles', 'Inspector'] as const) {
		const tab = page.getByRole('button', { name, exact: true });
		if (visible.includes(name)) {
			await expect.element(tab).toBeVisible();
		} else {
			await expect.element(tab).not.toBeInTheDocument();
		}
	}
}

function personalVMcp(ownerId = getProfileResponse.id) {
	const vmcp = createIssueTrackerVMcp();
	vmcp.userID = ownerId;
	return vmcp;
}

function orgVMcp() {
	const vmcp = createIssueTrackerVMcp();
	vmcp.userID = '';
	return vmcp;
}

function centerOf(el: Element) {
	const rect = el.getBoundingClientRect();
	return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
}

type Point = { x: number; y: number };

function pointer(el: HTMLElement, type: string, pointerId: number, at: Point) {
	el.dispatchEvent(
		new PointerEvent(type, {
			bubbles: true,
			cancelable: true,
			button: 0,
			pointerId,
			clientX: at.x,
			clientY: at.y
		})
	);
}

async function pressCard(locator: ReturnType<typeof page.getByRole>, pointerId: number) {
	const el = await locator.element();
	if (!(el instanceof HTMLElement)) throw new Error('Expected an HTMLElement');
	el.setPointerCapture = () => {};

	const from = centerOf(el);
	pointer(el, 'pointerdown', pointerId, from);
	return { el, from };
}

describe('VMcpDesigner.svelte', () => {
	afterEach(() => {
		(appPage.url as URL).searchParams.delete('view');
		(appPage.url as URL).searchParams.delete('inspector');
		(appPage.url as URL).searchParams.delete('connect');
		(appPage.url as URL).searchParams.delete('profile');
		(appPage.url as URL).searchParams.delete('tab');
		(appPage.url as URL).searchParams.delete('modify-tools');
		(appPage.url as URL).searchParams.delete('component');
		(appPage.url as URL).searchParams.delete('settings');
		vmcpInstances.current = { items: [], loading: false };
		responsive.isMobile = false;
		finishVMcpCreateHandoff();
	});

	describe('component with stored tool overrides', () => {
		it('opens the actions dialog instead of the tool editor', async () => {
			const vmcp = createIssueTrackerVMcp(toolOverrides);
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();

			const actions = page.getByCSS('dialog[open]');
			await expect.element(actions.getByRole('button', { name: 'Modify Tools' })).toBeVisible();
			await expect.element(actions.getByRole('button', { name: 'Remove GitHub' })).toBeVisible();
			await expect
				.element(actions.getByRole('heading', { name: 'Configure GitHub Tools' }))
				.not.toBeInTheDocument();
		});

		it('opens the tool editor from modify-tools and clears the param when dismissed', async () => {
			const vmcp = createIssueTrackerVMcp(toolOverrides);
			(appPage.url as URL).searchParams.set('modify-tools', `component-${componentEntry.id}`);
			await renderDesigner([componentEntry], vmcp);

			await expect.element(page.getByRole('button', { name: 'Refresh tools' })).toBeVisible();
			await page.getByRole('button', { name: 'Cancel' }).click();

			await expect
				.element(page.getByRole('button', { name: 'Refresh tools' }))
				.not.toBeInTheDocument();
			expect((appPage.url as URL).searchParams.get('modify-tools')).toBeNull();
		});

		it('renames the component and its tool prefix from Edit Details', async () => {
			const vmcp = createIssueTrackerVMcp(toolOverrides);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await page.getByRole('button', { name: 'Edit Details' }).click();

			const dialog = page.getByRole('dialog').filter({ hasText: 'Tool name prefix' });
			await expect.element(dialog.getByRole('heading', { name: 'Edit Details' })).toBeVisible();
			await expect.element(dialog.getByRole('textbox', { name: 'Name *' })).toHaveValue('GitHub');
			await expect
				.element(dialog.getByRole('textbox', { name: 'Tool name prefix' }))
				.toHaveValue('github_');

			await dialog.getByRole('textbox', { name: 'Name *' }).fill('GitHub EU');
			await dialog.getByRole('textbox', { name: 'Tool name prefix' }).fill('github_eu_');
			await dialog.getByRole('button', { name: 'Save' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0])[0]).toMatchObject({
				name: 'GitHub EU',
				toolPrefix: 'github_eu_'
			});
			await expect
				.element(page.getByRole('button', { name: 'GitHub EU', exact: true }))
				.toBeVisible();
		});

		it('rejects a blank name, a taken name, and a duplicate tool prefix', async () => {
			const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack' });
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(componentEntry, { toolPrefix: 'github_' }),
						createVMCPComponent(slack, { toolPrefix: 'slack_' })
					]
				},
				[componentEntry, slack]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, slack], vmcp);

			await componentBlock().click();
			await page.getByRole('button', { name: 'Edit Details' }).click();
			const dialog = page.getByRole('dialog').filter({ hasText: 'Tool name prefix' });

			await dialog.getByRole('textbox', { name: 'Name *' }).fill(' ');
			await expect.element(dialog.getByRole('alert')).toHaveTextContent('Enter a name.');
			await expect.element(dialog.getByRole('button', { name: 'Save' })).toBeDisabled();

			await dialog.getByRole('textbox', { name: 'Name *' }).fill('Slack');
			await expect
				.element(dialog.getByRole('alert'))
				.toHaveTextContent('A component named Slack already exists.');

			await dialog.getByRole('textbox', { name: 'Name *' }).fill('GitHub EU');
			await dialog.getByRole('textbox', { name: 'Tool name prefix' }).fill('slack_');
			await expect.element(dialog.getByText(/already uses the prefix/).last()).toBeVisible();
			await expect.element(dialog.getByRole('button', { name: 'Save' })).toBeDisabled();
			expect(update).not.toHaveBeenCalled();
		});

		it('rejects a prefix that makes two exposed tools share a name', async () => {
			const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack' });
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(componentEntry, {
							toolPrefix: 'gh_',
							toolOverrides: [{ name: 'hub_create', enabled: true }]
						}),
						createVMCPComponent(slack, {
							id: 'component-slack',
							name: 'Slack',
							toolPrefix: 'git_hub_',
							toolOverrides: [{ name: 'create', enabled: true }]
						})
					]
				},
				[componentEntry, slack]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, slack], vmcp);

			await componentBlock().click();
			await page.getByRole('button', { name: 'Edit Details' }).click();
			const dialog = page.getByRole('dialog').filter({ hasText: 'Tool name prefix' });

			await dialog.getByRole('textbox', { name: 'Tool name prefix' }).fill('git_');
			await expect
				.element(dialog.getByText('Existing tool(s) must maintain uniqueness.'))
				.toBeVisible();
			await expect.element(dialog.getByRole('button', { name: 'Save' })).toBeDisabled();

			await dialog.getByRole('textbox', { name: 'Tool name prefix' }).fill('gh_');
			await expect
				.element(dialog.getByText('Existing tool(s) must maintain uniqueness.'))
				.not.toBeInTheDocument();
			await expect.element(dialog.getByRole('button', { name: 'Save' })).toBeEnabled();
			expect(update).not.toHaveBeenCalled();
		});

		it('rejects a prefix that pushes an exposed tool name past 128 characters', async () => {
			const enabledName = 'e'.repeat(70);
			const vmcp = createIssueTrackerVMcp([
				{ name: enabledName, enabled: true },
				{ name: 'd'.repeat(120), enabled: false },
				{ name: 'r'.repeat(90), enabled: true, removed: true }
			]);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await page.getByRole('button', { name: 'Edit Details' }).click();
			const dialog = page.getByRole('dialog').filter({ hasText: 'Tool name prefix' });
			const prefix = dialog.getByRole('textbox', { name: 'Tool name prefix' });

			await prefix.fill('p'.repeat(50));
			await expect
				.element(dialog.getByText('Existing tool(s) cannot exceed 128 characters.'))
				.not.toBeInTheDocument();
			await expect.element(dialog.getByRole('button', { name: 'Save' })).toBeEnabled();

			await prefix.fill('p'.repeat(60));
			await expect
				.element(dialog.getByText('Existing tool(s) cannot exceed 128 characters.'))
				.toBeVisible();
			await expect.element(dialog.getByRole('button', { name: 'Save' })).toBeDisabled();
			expect(update).not.toHaveBeenCalled();
		});

		it('rejects save when two exposed tools on the component already share a name', async () => {
			const vmcp = createIssueTrackerVMcp([
				{ name: 'create_issue', enabled: true },
				{ name: 'list_issues', overrideName: 'create_issue', enabled: true }
			]);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await page.getByRole('button', { name: 'Edit Details' }).click();
			const dialog = page.getByRole('dialog').filter({ hasText: 'Tool name prefix' });

			await expect
				.element(dialog.getByText('Existing tool(s) must maintain uniqueness.'))
				.toBeVisible();
			await expect.element(dialog.getByRole('button', { name: 'Save' })).toBeDisabled();
			expect(update).not.toHaveBeenCalled();
		});

		it('edits the stored overrides from Modify Tools instead of running setup', async () => {
			const vmcp = createIssueTrackerVMcp(toolOverrides);
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await chooseModifyTools();

			await expect
				.element(page.getByRole('heading', { name: 'Configure GitHub Tools' }))
				.toBeVisible();
			const editor = page.getByRole('dialog').filter({ hasText: 'Configure GitHub Tools' });
			await expect.element(editor.getByText('github_create_issue').first()).toBeVisible();
			await expect.element(editor.getByText('github_list_issues').first()).toBeVisible();
			await expect.element(editor.getByPlaceholder('No prefix')).not.toBeInTheDocument();
			await expect.element(page.getByRole('button', { name: 'Refresh tools' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Get Started', exact: true }))
				.not.toBeInTheDocument();
		});

		it('saves the edited overrides back onto the vMCP', async () => {
			const vmcp = createIssueTrackerVMcp(toolOverrides);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);

			await renderDesigner([componentEntry], vmcp);
			await componentBlock().click();
			await chooseModifyTools();

			await page.getByRole('switch', { name: 'Enable Tool' }).click();
			await page.getByRole('button', { name: 'Confirm' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0])[0]).toMatchObject({
				mcpServerCatalogEntryID: componentEntry.id,
				toolPrefix: 'github_',
				toolOverrides: [
					{ name: 'create_issue', enabled: true },
					{ name: 'list_issues', enabled: true }
				]
			});
		});

		it('saves tool overrides only on the edited component', async () => {
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(componentEntry, {
							toolPrefix: 'github_',
							toolOverrides
						}),
						createVMCPComponent(componentEntry, {
							id: 'component-github-eu',
							name: 'GitHub EU',
							toolPrefix: 'github_eu_'
						})
					]
				},
				[componentEntry]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await chooseModifyTools();
			await page.getByRole('switch', { name: 'Enable Tool' }).click();
			await page.getByRole('button', { name: 'Confirm' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalledOnce());
			const saved = componentsFrom(update.mock.calls[0][0]);
			const source = saved.find((component) => component.name === 'GitHub');
			const sibling = saved.find((component) => component.name === 'GitHub EU');
			expect(source?.toolOverrides).toEqual([
				expect.objectContaining({ name: 'create_issue', enabled: true }),
				expect.objectContaining({ name: 'list_issues', enabled: true })
			]);
			expect(sibling?.toolOverrides).toBeUndefined();
			expect(sibling?.toolPrefix).toBe('github_eu_');
			await expect
				.element(page.getByRole('heading', { name: 'Configure GitHub Tools' }))
				.not.toBeInTheDocument();
		});

		it('refreshes tools from the server through the setup flow', async () => {
			const vmcp = createIssueTrackerVMcp(toolOverrides);
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await chooseModifyTools();
			await page.getByRole('button', { name: 'Refresh tools' }).click();

			await expect
				.element(page.getByRole('button', { name: 'Configure Tools', exact: true }))
				.toBeVisible();
		});

		it('confirms before saving a disabled tool that a profile explicitly allows', async () => {
			const vmcp = withExplicitToolGrant(createIssueTrackerVMcp(toolOverrides), ['create_issue']);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);

			await renderDesigner([componentEntry], vmcp);
			await componentBlock().click();
			await chooseModifyTools();

			await page.getByRole('switch', { name: 'Disable Tool' }).click();
			await page.getByRole('button', { name: 'Confirm' }).click();

			const warning = page
				.getByRole('dialog')
				.filter({ hasText: 'The following profile(s) will be impacted by these changes:' });
			await expect.element(warning.getByText('Confirm Save')).toBeVisible();
			await expect.element(warning.getByRole('cell', { name: 'Engineering' })).toBeVisible();
			await expect.element(warning.getByRole('cell', { name: 'create_issue' })).toBeVisible();
			expect(update).not.toHaveBeenCalled();

			await warning.getByRole('button', { name: 'Save' }).click();
			await vi.waitFor(() => expect(update).toHaveBeenCalledOnce());
			expect(componentsFrom(update.mock.calls[0][0])[0]).toMatchObject({
				toolOverrides: [
					{ name: 'create_issue', enabled: false },
					{ name: 'list_issues', enabled: false }
				]
			});
			await expect
				.element(page.getByRole('dialog').filter({ hasText: 'Update existing profile(s) now?' }))
				.not.toBeInTheDocument();
		});

		it('offers to update a profile when a refresh removes a tool that profile allows', async () => {
			const vmcp = withExplicitToolGrant(createIssueTrackerVMcp(toolOverrides), ['create_issue']);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			worker.use(
				http.post(
					`/api/vmcps/${vmcp.id}/components/${vmcp.components[0].id}/generate-tool-previews`,
					() =>
						HttpResponse.json({
							...componentEntry,
							manifest: {
								...componentEntry.manifest,
								toolPreview: [
									{ id: 'list_issues', name: 'list_issues', description: 'List issues' }
								]
							}
						})
				)
			);

			await renderDesigner([componentEntry], vmcp);
			await componentBlock().click();
			await chooseModifyTools();
			await page.getByRole('button', { name: 'Refresh tools' }).click();

			const editor = page
				.getByRole('dialog')
				.filter({ hasText: 'This tool is no longer available.' });
			await expect.element(editor).toBeVisible();
			await editor.getByRole('button', { name: 'Confirm' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalledOnce());
			expect(componentsFrom(update.mock.calls[0][0])[0]).toMatchObject({
				toolOverrides: [{ name: 'list_issues', enabled: false }]
			});

			const offer = page.getByRole('dialog').filter({ hasText: 'Update existing profile(s) now?' });
			await expect.element(offer.getByText('Update Profile(s)?')).toBeVisible();
			await expect.element(offer.getByRole('button', { name: 'Update Profile' })).toBeVisible();
			await expect.element(offer.getByRole('button', { name: 'Skip' })).toBeVisible();
		});
	});

	describe('component without stored tool overrides', () => {
		async function renderConfigurableGitHub() {
			const entry = createMCPCatalogEntry({
				id: 'entry-github',
				name: 'GitHub',
				manifest: {
					toolPreview: componentEntry.manifest.toolPreview,
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						{
							id: `component-${entry.id}`,
							name: entry.manifest.name ?? entry.id,
							mcpCatalogID: 'default',
							mcpServerCatalogEntryID: entry.id,
							catalogEntry: { manifest: entry.manifest },
							toolPrefix: 'github_',
							configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
						}
					]
				},
				[entry]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([entry], vmcp);
			return update;
		}

		function configurationDialog() {
			return page.getByRole('dialog', { name: 'Supply Configuration' });
		}

		async function waitForConfigurationAnimations() {
			await tick();
			await Promise.all(
				configurationDialog()
					.element()
					.getAnimations({ subtree: true })
					.map((animation) => animation.finished)
			);
		}

		it('hides configuration actions when a remote server has nothing to configure', async () => {
			const entry = createMCPCatalogEntry({
				id: 'entry-remote',
				name: 'Remote Server',
				runtime: 'remote',
				manifest: { remoteConfig: { fixedURL: 'https://example.com/mcp' } }
			});
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [createVMCPComponent(entry)]
				},
				[entry]
			);
			await renderDesigner([entry], vmcp);

			await page.getByRole('button', { name: 'Remote Server', exact: true }).click();
			await expect.element(page.getByRole('button', { name: 'Modify Tools' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Change Configuration' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'View Configuration' }))
				.not.toBeInTheDocument();
		});

		it('offers modifying tools or deleting the server', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();

			await expect.element(page.getByRole('button', { name: 'Modify Tools' })).toBeVisible();
			await expect.element(page.getByRole('button', { name: 'Remove GitHub' })).toBeVisible();
			await expect.element(page.getByRole('button', { name: 'Modify Tools' })).toBeEnabled();
			await expect
				.element(page.getByRole('button', { name: 'Change Configuration' }))
				.toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Get Started', exact: true }))
				.not.toBeInTheDocument();
		});

		it('discovers and saves tools with temporary user-supplied credentials', async () => {
			const entry = createMCPCatalogEntry({
				...componentEntry,
				name: 'GitHub',
				manifest: {
					...componentEntry.manifest,
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Discovery credential',
							required: true,
							sensitive: true,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack' });
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(entry, {
							toolPrefix: 'github_',
							configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
						}),
						createVMCPComponent(slack)
					]
				},
				[entry, slack]
			);
			const update = vi.fn();
			const preview = vi.fn();
			mockUpdateVMcp(vmcp, update);
			worker.use(
				http.post(
					`/api/vmcps/${vmcp.id}/components/${vmcp.components[0].id}/generate-tool-previews`,
					async ({ request }) => {
						preview(await request.json());
						return HttpResponse.json(componentEntry);
					}
				)
			);
			await renderDesigner([entry, slack], vmcp);

			await componentBlock().click();

			const modify = page.getByRole('button', { name: 'Modify Tools' });
			await expect.element(modify).toBeEnabled();
			await expect.element(page.getByRole('button', { name: 'Remove GitHub' })).toBeEnabled();
			await modify.click();
			await expect.element(page.getByRole('button', { name: 'Configure Tools' })).toBeDisabled();
			await page.getByLabelText('API token', { exact: false }).fill('preview-secret');
			await expect.element(page.getByRole('button', { name: 'Configure Tools' })).toBeEnabled();
			await page.getByRole('button', { name: 'Configure Tools' }).click();
			await vi.waitFor(() => expect(preview).toHaveBeenCalledWith({ API_TOKEN: 'preview-secret' }));
			await expect
				.element(page.getByRole('heading', { name: 'Configure GitHub Tools' }))
				.toBeVisible();
			await expect.element(page.getByText('create_issue', { exact: true }).first()).toBeVisible();
			expect(preview).toHaveBeenCalledWith({ API_TOKEN: 'preview-secret' });
			await page.getByRole('switch', { name: 'Disable Tool' }).nth(1).click();
			await page.getByRole('button', { name: 'Confirm' }).click();
			await vi.waitFor(() => expect(update).toHaveBeenCalledOnce());
			expect(componentsFrom(update.mock.calls[0][0])[0]).toMatchObject({
				configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }],
				toolOverrides: [
					{ name: 'create_issue', enabled: true },
					{ name: 'list_issues', enabled: false }
				]
			});
			expect(JSON.stringify(update.mock.calls)).not.toContain('preview-secret');
		});

		it('shows existing configuration policies and cancels without saving', async () => {
			const update = await renderConfigurableGitHub();

			await componentBlock().click();
			await page.getByRole('button', { name: 'Change Configuration' }).click();
			await expect
				.element(page.getByRole('combobox', { name: 'API token policy' }))
				.toHaveValue('userAllowed');
			await waitForConfigurationAnimations();

			await page.getByRole('button', { name: 'Cancel' }).click();
			await expect.element(configurationDialog()).not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Modify Tools' }))
				.not.toBeInTheDocument();
			expect(update).not.toHaveBeenCalled();
		});

		it('edits existing configuration policies from the actions dialog', async () => {
			const update = await renderConfigurableGitHub();

			await componentBlock().click();
			await page.getByRole('button', { name: 'Change Configuration' }).click();
			await page.getByRole('combobox', { name: 'API token policy' }).selectOptions('Preconfigured');
			await page.getByCSS('#fixed-API_TOKEN').fill('secret');
			const advanced = page
				.getByRole('dialog')
				.getByRole('checkbox', { name: 'Advanced', exact: true });
			await expect.element(advanced).toBeInTheDocument();
			const advancedInput = advanced.element() as HTMLInputElement;
			if (!advancedInput.checked) advancedInput.click();
			await waitForConfigurationAnimations();
			await page.getByRole('checkbox', { name: 'Force single-user' }).click();
			await page.getByRole('button', { name: 'Save' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0])[0]).toMatchObject({
				configuration: [{ key: 'API_TOKEN', policy: 'fixed', value: 'secret' }],
				forceSingleUser: true
			});
		});

		it('starts the tool setup flow from Modify Tools', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await page.getByRole('button', { name: 'Modify Tools' }).click();

			await expect
				.element(page.getByRole('button', { name: 'Configure Tools', exact: true }))
				.toBeVisible();
		});

		it('opens tool setup from modify-tools', async () => {
			const vmcp = createIssueTrackerVMcp();
			(appPage.url as URL).searchParams.set('modify-tools', `component-${componentEntry.id}`);
			await renderDesigner([componentEntry], vmcp);

			await expect
				.element(page.getByRole('button', { name: 'Configure Tools', exact: true }))
				.toBeVisible();
		});

		it('removes the server from the vMCP without visiting the setup flow', async () => {
			const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack' });
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(componentEntry, { toolPrefix: 'github_' }),
						createVMCPComponent(slack)
					]
				},
				[componentEntry, slack]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);

			await renderDesigner([componentEntry, slack], vmcp);
			await componentBlock().click();
			await page.getByRole('button', { name: 'Remove GitHub' }).click();

			await expect.element(page.getByText('Confirm Remove')).toBeVisible();
			await page.getByRole('button', { name: "Yes, I'm sure" }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0])).toEqual([
				expect.objectContaining({ mcpServerCatalogEntryID: slack.id, name: 'Slack' })
			]);
		});

		it('disables Remove when the vMCP has only one server', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);

			await renderDesigner([componentEntry], vmcp);
			await componentBlock().click();

			const remove = page.getByRole('button', { name: 'Remove GitHub' });
			await expect.element(remove).toBeDisabled();
			await expect.element(page.getByText('Confirm Remove')).not.toBeVisible();

			const trigger = (await remove.element()).parentElement;
			trigger?.dispatchEvent(new MouseEvent('mouseenter', { bubbles: true }));
			await expect
				.element(page.getByRole('tooltip'))
				.toHaveTextContent('VMCP requires at least one component.');

			expect(update).not.toHaveBeenCalled();
			await expect.element(componentBlock()).toBeVisible();
		});
	});

	describe('catalog-synced component', () => {
		const sourceURL = 'https://github.com/example/catalog';

		it('shows stored tool overrides without letting them be changed', async () => {
			const vmcp = { ...createIssueTrackerVMcp(toolOverrides), sourceURL };
			await renderDesigner([componentEntry], vmcp);

			await componentBlock().click();
			await expect.element(page.getByRole('button', { name: 'View Tools' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Remove GitHub' }))
				.not.toBeInTheDocument();
			await page.getByRole('button', { name: 'View Tools' }).click();

			const editor = page.getByRole('dialog').filter({ hasText: 'They cannot be changed here.' });
			await expect
				.element(editor.getByRole('heading', { name: 'View GitHub Tools' }))
				.toBeVisible();
			await expect.element(editor.getByText('github_create_issue')).toBeVisible();
			await expect.element(editor.getByText('github_list_issues')).toBeVisible();
			await expect.element(editor.getByPlaceholder('No prefix')).not.toBeInTheDocument();
			await expect
				.element(editor.getByRole('button', { name: 'Refresh tools' }))
				.not.toBeInTheDocument();
			await expect.element(editor.getByRole('button', { name: 'Confirm' })).not.toBeInTheDocument();
			await expect.element(editor.getByRole('button', { name: 'Clear' })).not.toBeInTheDocument();
			await expect
				.element(editor.getByRole('button', { name: 'Customize' }))
				.not.toBeInTheDocument();
			await expect.element(editor.getByRole('switch', { name: 'Disable Tool' })).toBeDisabled();
			await expect.element(editor.getByRole('switch', { name: 'Enable Tool' })).toBeDisabled();
			await expect.element(editor.getByRole('switch', { name: 'Enable All Tools' })).toBeDisabled();
		});

		it('opens configuration without letting it be changed', async () => {
			const entry = createMCPCatalogEntry({
				id: 'entry-github',
				name: 'GitHub',
				manifest: {
					toolPreview: componentEntry.manifest.toolPreview,
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					sourceURL,
					components: [
						createVMCPComponent(entry, {
							toolPrefix: 'github_',
							configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
						})
					]
				},
				[entry]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			worker.use(
				http.post(`/api/vmcps/${vmcp.id}/reveal`, () => HttpResponse.json({ components: {} }))
			);
			await renderDesigner([entry], vmcp);

			await page.getByRole('button', { name: 'GitHub', exact: true }).click();
			await page.getByRole('button', { name: 'View Configuration' }).click();

			const configuration = page
				.getByRole('dialog')
				.filter({ hasText: 'Configuration for GitHub' });
			await expect
				.element(configuration.getByRole('heading', { name: 'View GitHub' }))
				.toBeVisible();
			await expect.element(configuration.getByText(/cannot be changed here/)).toBeVisible();
			const policy = configuration.getByRole('combobox', { name: 'API token policy' });
			await expect.element(policy).toBeDisabled();
			await expect.element(policy).toHaveValue('userAllowed');
			await expect
				.element(configuration.getByRole('button', { name: 'Save' }))
				.not.toBeInTheDocument();
			await expect.element(configuration.getByRole('button', { name: 'Close' })).toBeVisible();
			expect(update).not.toHaveBeenCalled();
		});

		it('shows catalog tool previews without discovery or authentication', async () => {
			const entry = createMCPCatalogEntry({
				id: 'entry-github',
				name: 'GitHub',
				manifest: {
					toolPreview: componentEntry.manifest.toolPreview,
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					sourceURL,
					components: [
						createVMCPComponent(entry, {
							toolPrefix: 'github_',
							configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
						})
					]
				},
				[entry]
			);
			const componentId = vmcp.components[0].id;
			const preview = vi.fn();
			const oauth = vi.fn();
			worker.use(
				http.post(`/api/vmcps/${vmcp.id}/components/${componentId}/generate-tool-previews`, () => {
					preview();
					return HttpResponse.json({ message: 'forbidden' }, { status: 403 });
				}),
				http.post(
					`/api/vmcps/${vmcp.id}/components/${componentId}/generate-tool-previews/oauth-url`,
					() => {
						oauth();
						return HttpResponse.json({ oauthURL: 'https://oauth.example/authorize' });
					}
				)
			);

			await renderDesigner([entry], vmcp);
			await page.getByRole('button', { name: 'GitHub', exact: true }).click();
			await page.getByRole('button', { name: 'View Tools' }).click();

			const editor = page.getByRole('dialog').filter({ hasText: 'They cannot be changed here.' });
			await expect
				.element(editor.getByRole('heading', { name: 'View GitHub Tools' }))
				.toBeVisible();
			await expect.element(editor.getByText('github_create_issue')).toBeVisible();
			await expect.element(editor.getByText('github_list_issues')).toBeVisible();
			await expect.element(page.getByLabelText('API token', { exact: false })).not.toBeVisible();
			await expect
				.element(page.getByRole('link', { name: 'Authenticate' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Configure Tools' }))
				.not.toBeInTheDocument();
			await expect.element(editor.getByRole('button', { name: 'Confirm' })).not.toBeInTheDocument();
			await expect
				.element(editor.getByRole('switch', { name: 'Disable Tool' }).first())
				.toBeDisabled();
			expect(preview).not.toHaveBeenCalled();
			expect(oauth).not.toHaveBeenCalled();
		});
	});

	describe('dragging a server from the panel onto the canvas', () => {
		const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack' });
		let listSlackServers: ReturnType<typeof mockEntryDetails>;

		function lockedCatalogEntry(id: string) {
			return createMCPCatalogEntry({
				id,
				name: 'Locked Slack',
				manifest: {
					shortDescription: 'Already configured',
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token stored on the catalog entry',
							required: true,
							sensitive: true,
							value: '',
							static: true,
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
						},
						{
							key: 'SECRET',
							name: 'Secret',
							description: 'Redacted catalog secret',
							required: true,
							sensitive: true,
							value: '******',
							usage: 'env'
						},
						{
							key: 'BOUND',
							name: 'Bound',
							description: 'Secret binding',
							required: true,
							sensitive: true,
							value: '',
							secretBinding: { name: 'config', key: 'token' },
							usage: 'env'
						}
					]
				}
			});
		}

		beforeEach(() => {
			listSlackServers = mockEntryDetails(slack);
		});

		function vmcpCard() {
			return page.getByCSS('[data-vmcp-node]');
		}

		async function dragSlackOnto(target: Element, pointerId: number) {
			const { el } = await pressCard(panelCard('Slack'), pointerId);
			const to = centerOf(target);
			pointer(el, 'pointermove', pointerId, to);
			await tick();
			return { el, to };
		}

		async function dragSlackOntoVMcp(pointerId: number) {
			return dragSlackOnto(await vmcpCard().element(), pointerId);
		}

		it('marks both the dragged card and the vMCP it is linked to', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry, slack], vmcp);

			await dragSlackOntoVMcp(12);

			await expect.element(panelCard('Slack')).toHaveClass(/opacity-30/);
			await expect.element(page.getByCSS('.vmcp-drop-target').first()).toBeInTheDocument();
		});

		it('adds the dropped server to the vMCP it landed on', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, slack], vmcp);

			const { el, to } = await dragSlackOntoVMcp(13);
			pointer(el, 'pointerup', 13, to);

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: slack.id,
				name: slack.manifest.name
			});
		});

		async function dropGitHubOnVMcp(pointerId: number) {
			const { el } = await pressCard(panelCard('GitHub'), pointerId);
			const to = centerOf(await vmcpCard().element());
			pointer(el, 'pointermove', pointerId, to);
			await tick();
			pointer(el, 'pointerup', pointerId, to);
		}

		function duplicateComponentDialog() {
			return page.getByRole('dialog').filter({ hasText: 'Rename MCP Server' });
		}

		const sharedToolCases = [
			{
				title: 'prefixes tools shared by separate catalog connections',
				previousOverrides: toolOverrides,
				prefix: 'github_work_'
			},
			{
				title: 'skips a prefix that would collide with a preview-only sibling tool',
				previousOverrides: undefined,
				prefix: 'github_work_2_'
			},
			{
				title: 'keeps tool names when only disabled sibling tools share them',
				previousOverrides: [{ name: 'create_issue' }, { name: 'list_issues' }],
				prefix: ''
			}
		] satisfies { title: string; previousOverrides: ToolOverride[] | undefined; prefix: string }[];

		for (const { title, previousOverrides, prefix } of sharedToolCases) {
			it(title, async () => {
				const entry = createMCPCatalogEntry({
					id: 'entry-github-work',
					name: 'GitHub Work',
					runtime: 'remote',
					manifest: { remoteConfig: { fixedURL: 'https://example.com/work/mcp' } }
				});
				const originalEntry = createMCPCatalogEntry({
					id: componentEntry.id,
					name: 'GitHub',
					runtime: 'remote',
					manifest: {
						remoteConfig: { fixedURL: 'https://example.com/personal/mcp' },
						toolPreview: [
							...(componentEntry.manifest.toolPreview ?? []),
							{ id: 'github_work_create_issue', name: 'github_work_create_issue' }
						]
					}
				});
				const vmcp = createVMCP(
					{
						components: [createVMCPComponent(originalEntry, { toolOverrides: previousOverrides })]
					},
					[originalEntry]
				);
				const update = vi.fn();
				let current = vmcp;
				const componentId = 'component-github-work';
				worker.use(
					http.get(`/api/vmcps/${vmcp.id}`, () => HttpResponse.json(current)),
					http.put(`/api/vmcps/${vmcp.id}`, async ({ request }) => {
						const manifest = (await request.json()) as VMCPManifest;
						update(manifest);
						current = {
							...current,
							...manifest,
							components: componentsFrom(manifest).map((component) => ({
								...component,
								id: component.id || componentId
							}))
						};
						return HttpResponse.json(current);
					}),
					http.post(`/api/vmcps/${vmcp.id}/components/${componentId}/generate-tool-previews`, () =>
						HttpResponse.json({
							...entry,
							manifest: { ...entry.manifest, toolPreview: componentEntry.manifest.toolPreview }
						})
					)
				);
				mockEntryDetails(entry);
				await renderDesigner([originalEntry, entry], vmcp);

				const { el } = await pressCard(panelCard('GitHub Work'), 37);
				const to = centerOf(await vmcpCard().element());
				pointer(el, 'pointermove', 37, to);
				await tick();
				pointer(el, 'pointerup', 37, to);

				const addTools = page.getByRole('dialog').filter({ hasText: 'Add Tools' });
				await addTools.getByRole('button', { name: /Managed/ }).click();
				await page.getByRole('button', { name: 'Configure Tools', exact: true }).click();

				const editor = page.getByRole('dialog').filter({ hasText: 'Create an issue' });
				const confirm = editor.getByRole('button', { name: 'Confirm' });
				await expect.element(confirm).toBeEnabled();
				await expect
					.element(editor.getByText(`${prefix}create_issue`, { exact: true }))
					.toBeVisible();
				await confirm.click();

				await vi.waitFor(() => expect(update).toHaveBeenCalledTimes(2));
				const [original, added] = componentsFrom(update.mock.calls[1][0]);
				expect(original).toEqual(vmcp.components[0]);
				expect(added).toMatchObject({
					id: componentId,
					mcpServerCatalogEntryID: entry.id,
					toolPrefix: prefix,
					toolOverrides: toolOverrides.map((tool) => ({ ...tool, enabled: true }))
				});
				expect(added.toolOverrides?.map((tool) => tool.overrideName)).toEqual([
					undefined,
					undefined
				]);
			});
		}

		it('asks for a different component name when a catalog entry is added again from mobile', async () => {
			responsive.isMobile = true;
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			mockEntryDetails(componentEntry);
			await renderDesigner([componentEntry], vmcp);

			await page.getByRole('button', { name: 'Click to view GitHub' }).click();

			const details = page.getByRole('dialog').filter({ hasText: 'GitHub' });
			const add = details.getByRole('button', { name: 'Add to vMCP' });
			await expect.element(add).toBeEnabled();
			await add.click();

			const dialog = duplicateComponentDialog();
			await expect.element(dialog).toBeVisible();
			await expect.element(dialog.getByRole('textbox', { name: 'Name' })).toHaveValue('GitHub 2');
			await dialog.getByRole('button', { name: 'Continue' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: componentEntry.id,
				name: 'GitHub 2',
				toolPrefix: 'github-2_'
			});
		});

		it('asks for a different component name when the catalog entry is already on the vMCP', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			mockEntryDetails(componentEntry);
			await renderDesigner([componentEntry], vmcp);

			await dropGitHubOnVMcp(31);

			const dialog = duplicateComponentDialog();
			await expect.element(dialog).toBeVisible();
			await expect
				.element(dialog.getByText('GitHub has already been added to this vMCP', { exact: false }))
				.toBeVisible();
			const name = dialog.getByRole('textbox', { name: 'Name' });
			await expect.element(name).toHaveValue('GitHub 2');
			expect(update).not.toHaveBeenCalled();

			await name.fill('GitHub');
			await expect
				.element(dialog.getByRole('alert'))
				.toHaveTextContent('A component named GitHub already exists.');
			await expect.element(dialog.getByRole('button', { name: 'Continue' })).toBeDisabled();
			expect(update).not.toHaveBeenCalled();

			await name.fill('GitHub EU');
			await expect.element(dialog.getByRole('alert')).not.toBeInTheDocument();
			await dialog.getByRole('button', { name: 'Continue' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: componentEntry.id,
				name: 'GitHub EU'
			});
			await expect.element(dialog).not.toBeInTheDocument();
			await expect
				.element(page.getByRole('dialog').filter({ hasText: 'Add Tools' }).getByText('GitHub EU'))
				.toBeVisible();
		});

		it('saves tool overrides on the renamed copy of a catalog entry', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			let current = vmcp;
			worker.use(
				http.get(`/api/vmcps/${vmcp.id}`, () => HttpResponse.json(current)),
				http.put(`/api/vmcps/${vmcp.id}`, async ({ request }) => {
					const manifest = (await request.json()) as VMCPManifest;
					update(manifest);
					current = {
						...current,
						...manifest,
						components: (manifest.components ?? []).map((component, index) => ({
							...component,
							id: component.id || `component-added-${index}`
						}))
					};
					return HttpResponse.json(current);
				})
			);
			mockEntryDetails(componentEntry);
			await renderDesigner([componentEntry], vmcp);

			await dropGitHubOnVMcp(34);
			await page.getByRole('button', { name: 'Continue' }).click();

			const addTools = page.getByRole('dialog').filter({ hasText: 'Add Tools' });
			await expect.element(addTools.getByText('GitHub 2')).toBeVisible();
			await addTools.getByRole('button', { name: /Managed/ }).click();
			await page.getByRole('button', { name: 'Configure Tools', exact: true }).click();
			await page.getByRole('button', { name: 'Confirm' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalledTimes(2));
			const saved = componentsFrom(update.mock.calls[1][0]);
			expect(saved.find((component) => component.name === 'GitHub')?.toolOverrides).toBeUndefined();
			expect(
				saved.find((component) => component.name === 'GitHub 2')?.toolOverrides?.length
			).toBeGreaterThan(0);
		});

		it('rejects a duplicate component name that derives an existing tool prefix', async () => {
			const vmcp = createIssueTrackerVMcp();
			vmcp.components[0].toolPrefix = 'github-eu_';
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			mockEntryDetails(componentEntry);
			await renderDesigner([componentEntry], vmcp);

			await dropGitHubOnVMcp(36);
			const dialog = duplicateComponentDialog();
			const name = dialog.getByRole('textbox', { name: 'Name' });
			await name.fill('GitHub EU');

			await expect
				.element(dialog.getByRole('alert'))
				.toHaveTextContent(
					'Another component already uses the prefix "github-eu_". Non-empty prefixes must be unique across components.'
				);
			await expect.element(dialog.getByRole('button', { name: 'Continue' })).toBeDisabled();
			expect(update).not.toHaveBeenCalled();

			await name.fill('GitHub US');
			await expect.element(dialog.getByRole('alert')).not.toBeInTheDocument();
			await dialog.getByRole('button', { name: 'Continue' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				name: 'GitHub US',
				toolPrefix: 'github-us_'
			});
		});

		it('keeps underscores when deriving the duplicate component tool prefix', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			mockEntryDetails(componentEntry);
			await renderDesigner([componentEntry], vmcp);

			await dropGitHubOnVMcp(35);
			const dialog = duplicateComponentDialog();
			await dialog.getByRole('textbox', { name: 'Name' }).fill('GitHub_2');
			await dialog.getByRole('button', { name: 'Continue' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				name: 'GitHub_2',
				toolPrefix: 'github_2_'
			});
		});

		it('does nothing when the duplicate component dialog is cancelled', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			mockEntryDetails(componentEntry);
			await renderDesigner([componentEntry], vmcp);

			await dropGitHubOnVMcp(32);

			const dialog = duplicateComponentDialog();
			await expect.element(dialog).toBeVisible();
			await dialog.getByRole('button', { name: 'Cancel' }).click();

			await expect.element(dialog).not.toBeInTheDocument();
			expect(update).not.toHaveBeenCalled();
		});

		it('keeps the renamed component when a duplicate catalog entry needs configuration', async () => {
			const entry = createMCPCatalogEntry({
				id: 'entry-github',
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
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(entry),
						createVMCPComponent(entry, { id: 'component-github-2', name: 'GitHub 2' })
					]
				},
				[entry]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			mockEntryDetails(entry);
			await renderDesigner([entry], vmcp);

			await dropGitHubOnVMcp(33);

			const dialog = duplicateComponentDialog();
			await expect.element(dialog.getByRole('textbox', { name: 'Name' })).toHaveValue('GitHub 3');
			await dialog.getByRole('button', { name: 'Continue' }).click();

			await expect.element(page.getByRole('heading', { name: /Configure GitHub/ })).toBeVisible();
			expect(update).not.toHaveBeenCalled();

			await page
				.getByRole('combobox', { name: 'API token policy' })
				.selectOptions('Provided at connection');
			await page.getByRole('button', { name: 'Next' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: entry.id,
				name: 'GitHub 3',
				configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
			});
		});

		it('adds a dropped server without configuration when no field is editable', async () => {
			const locked = lockedCatalogEntry('entry-locked-add');
			mockEntryDetails(locked);
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, locked], vmcp);

			const { el } = await pressCard(panelCard('Locked Slack'), 31);
			const to = centerOf(await vmcpCard().element());
			pointer(el, 'pointermove', 31, to);
			await tick();
			pointer(el, 'pointerup', 31, to);

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			const added = componentsFrom(update.mock.calls[0][0]).at(-1);
			expect(added?.mcpServerCatalogEntryID).toBe(locked.id);
			expect(added?.configuration).toEqual([
				{ key: 'REGION', policy: 'fixed', value: 'us-east-1' },
				{ key: 'SECRET', policy: 'fixed' }
			]);
			await expect
				.element(page.getByRole('heading', { name: /Configure Locked Slack/ }))
				.not.toBeInTheDocument();
		});

		it('keeps an unconfigured server visible but disabled', async () => {
			const salesforce = unconfiguredSalesforceEntry();
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, salesforce], vmcp);

			const card = page.getByCSS('#mcp-server-card-entry-salesforce');
			await expect.element(card).toBeVisible();
			await expect.element(card).toBeDisabled();
			await expect
				.element(page.getByLabelText('Administrator configuration required'))
				.toBeVisible();
			(await card.element()).parentElement?.dispatchEvent(
				new MouseEvent('mouseenter', { bubbles: true })
			);
			await expect
				.element(page.getByRole('tooltip'))
				.toHaveTextContent(
					'An administrator must finish configuring this MCP server on the MCP Servers page before it can be added to a vMCP.'
				);
			expect(update).not.toHaveBeenCalled();
		});

		it('still drops when later pointer events fire on the canvas instead of the source card', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, slack], vmcp);

			await pressCard(panelCard('Slack'), 21);
			const canvas = await page.getByCSS('[data-vmcp-canvas]').element();
			if (!(canvas instanceof HTMLElement)) throw new Error('Expected an HTMLElement');
			const to = centerOf(await vmcpCard().element());
			pointer(canvas, 'pointermove', 21, to);
			await tick();
			pointer(canvas, 'pointerup', 21, to);

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: slack.id,
				name: slack.manifest.name
			});
			await expect.element(page.getByCSS('[data-vmcp-drag-overlay]')).not.toBeInTheDocument();
		});

		it('collects configuration policies before adding a server with config', async () => {
			const tokenSlack = createMCPCatalogEntry({
				id: 'entry-slack-token',
				name: 'Token Slack',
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
			mockEntryDetails(tokenSlack);
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			worker.use(
				http.get('/api/mcp-server-binding-secrets', () =>
					HttpResponse.json({ items: [{ name: 'token-secret', keys: ['token'] }] })
				)
			);
			await renderDesigner([componentEntry, tokenSlack], vmcp, { kubernetes: true });

			const { el } = await pressCard(panelCard('Token Slack'), 18);
			const to = centerOf(await vmcpCard().element());
			pointer(el, 'pointermove', 18, to);
			await tick();
			pointer(el, 'pointerup', 18, to);

			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.toBeVisible();
			await expect.element(page.getByCSS('#secret-binding-source-API_TOKEN')).toBeVisible();
			await expect.element(page.getByRole('button', { name: 'Cancel' })).toBeVisible();
			expect(update).not.toHaveBeenCalled();

			await page
				.getByRole('combobox', { name: 'API token policy' })
				.selectOptions('Provided at connection');
			await page.getByRole('button', { name: 'Next' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: tokenSlack.id,
				name: tokenSlack.manifest.name,
				configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
			});
			await expect.element(page.getByRole('heading', { name: 'Add Tools' })).toBeVisible();
		});

		it('keeps catalog policies the configuration dialog omits when adding a server', async () => {
			const regional = createMCPCatalogEntry({
				id: 'entry-regional-add',
				name: 'Regional',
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
				}
			});
			mockEntryDetails(regional);
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, regional], vmcp);

			const { el } = await pressCard(panelCard('Regional'), 28);
			const to = centerOf(await vmcpCard().element());
			pointer(el, 'pointermove', 28, to);
			await tick();
			pointer(el, 'pointerup', 28, to);

			await expect.element(page.getByRole('heading', { name: /Configure Regional/ })).toBeVisible();
			await page
				.getByRole('combobox', { name: 'API token policy' })
				.selectOptions('Provided at connection');
			await page.getByRole('button', { name: 'Next' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)?.configuration).toEqual([
				{ key: 'API_TOKEN', policy: 'userAllowed' },
				{ key: 'REGION', policy: 'fixed', value: 'us-east-1' }
			]);
		});

		it('drops the added server when configuration is cancelled', async () => {
			const tokenSlack = createMCPCatalogEntry({
				id: 'entry-slack-cancel',
				name: 'Token Slack',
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
			mockEntryDetails(tokenSlack);
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, tokenSlack], vmcp);

			const { el } = await pressCard(panelCard('Token Slack'), 23);
			const to = centerOf(await vmcpCard().element());
			pointer(el, 'pointermove', 23, to);
			await tick();
			pointer(el, 'pointerup', 23, to);

			await expect.element(page.getByRole('button', { name: 'Cancel' })).toBeVisible();
			await page.getByRole('button', { name: 'Cancel' }).click();

			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.not.toBeInTheDocument();
			expect(update).not.toHaveBeenCalled();
		});

		it('offers tool selection after configuration when no policy is user-supplied', async () => {
			const tokenSlack = createMCPCatalogEntry({
				id: 'entry-slack-fixed',
				name: 'Token Slack',
				manifest: {
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			mockEntryDetails(tokenSlack);
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, tokenSlack], vmcp);

			const { el } = await pressCard(panelCard('Token Slack'), 19);
			const to = centerOf(await vmcpCard().element());
			pointer(el, 'pointermove', 19, to);
			await tick();
			pointer(el, 'pointerup', 19, to);

			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.toBeVisible();
			await page.getByCSS('#fixed-API_TOKEN').fill('secret');
			await page.getByRole('button', { name: 'Next' }).click();

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: tokenSlack.id,
				configuration: [{ key: 'API_TOKEN', policy: 'fixed', value: 'secret' }]
			});
			await expect.element(page.getByRole('heading', { name: 'Add Tools' })).toBeVisible();
		});

		it('adds the dropped server when the pointer is anywhere on the canvas', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, slack], vmcp);

			const canvas = await page.getByCSS('[data-vmcp-canvas]').element();
			const rect = canvas.getBoundingClientRect();
			const { el } = await pressCard(panelCard('Slack'), 16);
			const to = { x: rect.right - 16, y: rect.bottom - 16 };
			pointer(el, 'pointermove', 16, to);
			await tick();
			pointer(el, 'pointerup', 16, to);

			await vi.waitFor(() => expect(update).toHaveBeenCalled());
			expect(componentsFrom(update.mock.calls[0][0]).at(-1)).toMatchObject({
				mcpServerCatalogEntryID: slack.id,
				name: slack.manifest.name
			});
		});

		it('creates a vMCP from a drop anywhere on the empty canvas', async () => {
			await renderDesigner([componentEntry, slack]);

			const canvas = await page.getByCSS('[data-vmcp-canvas]').element();
			const rect = canvas.getBoundingClientRect();
			const { el } = await pressCard(panelCard('Slack'), 17);
			const to = { x: rect.left + 16, y: rect.top + 16 };
			pointer(el, 'pointermove', 17, to);
			await tick();
			pointer(el, 'pointerup', 17, to);

			const createDialog = page.getByRole('dialog').filter({ hasText: 'Create vMCP' });
			await expect.element(createDialog).toBeVisible();
			await createDialog.getByRole('textbox', { name: 'Name' }).fill('Chat Gateway');
			await createDialog.getByRole('textbox', { name: 'Description' }).fill('Gateway tools');
		});

		it('creates a vMCP without configuration when the dropped server has no editable fields', async () => {
			const locked = lockedCatalogEntry('entry-locked-create');
			mockEntryDetails(locked);
			const create = vi.fn();
			worker.use(
				http.post('/api/vmcps', async ({ request }) => {
					const manifest = (await request.json()) as VMCPManifest;
					create(manifest);
					return HttpResponse.json(createVMCP({ ...manifest, id: 'vmcp-created' }, [locked]));
				})
			);
			await renderDesigner([componentEntry, locked]);

			const { el } = await pressCard(panelCard('Locked Slack'), 32);
			const to = centerOf(await page.getByRole('button', { name: /Create New vMCP/ }).element());
			pointer(el, 'pointermove', 32, to);
			await tick();
			pointer(el, 'pointerup', 32, to);

			await expect.element(page.getByRole('dialog').getByText('Create vMCP').first()).toBeVisible();
			await page.getByRole('button', { name: 'Create', exact: true }).click();

			await vi.waitFor(() => expect(create).toHaveBeenCalledOnce());
			const added = componentsFrom(create.mock.calls[0][0])[0];
			expect(added?.mcpServerCatalogEntryID).toBe(locked.id);
			expect(added?.configuration).toEqual([
				{ key: 'REGION', policy: 'fixed', value: 'us-east-1' },
				{ key: 'SECRET', policy: 'fixed' }
			]);
			await expect
				.element(page.getByRole('heading', { name: /Configure Locked Slack/ }))
				.not.toBeInTheDocument();
		});

		it('opens create before configuring a dropped server', async () => {
			const tokenSlack = createMCPCatalogEntry({
				id: 'entry-slack-create',
				name: 'Token Slack',
				manifest: {
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			mockEntryDetails(tokenSlack);
			await renderDesigner([componentEntry, tokenSlack]);

			const { el } = await pressCard(panelCard('Token Slack'), 20);
			const to = centerOf(await page.getByRole('button', { name: /Create New vMCP/ }).element());
			pointer(el, 'pointermove', 20, to);
			await tick();
			pointer(el, 'pointerup', 20, to);

			const createDialog = page.getByRole('dialog').filter({ hasText: 'Create vMCP' });
			await expect.element(createDialog).toBeVisible();
			await createDialog.getByRole('textbox', { name: 'Name' }).fill('Chat Gateway');
			await createDialog.getByRole('textbox', { name: 'Description' }).fill('Gateway tools');
			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.not.toBeInTheDocument();
		});

		it('drops vMCP creation when configuration is cancelled', async () => {
			const tokenSlack = createMCPCatalogEntry({
				id: 'entry-slack-create-cancel',
				name: 'Token Slack',
				manifest: {
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			mockEntryDetails(tokenSlack);
			const create = vi.fn();
			worker.use(
				http.post('/api/vmcps', () => {
					create();
					return HttpResponse.json({});
				})
			);
			await renderDesigner([componentEntry, tokenSlack]);

			const { el } = await pressCard(panelCard('Token Slack'), 24);
			const to = centerOf(await page.getByRole('button', { name: /Create New vMCP/ }).element());
			pointer(el, 'pointermove', 24, to);
			await tick();
			pointer(el, 'pointerup', 24, to);

			await expect.element(page.getByRole('dialog').getByText('Create vMCP').first()).toBeVisible();
			await page.getByRole('button', { name: 'Create', exact: true }).click();
			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.toBeVisible();
			await page.getByRole('button', { name: 'Cancel' }).click();

			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('dialog').getByText('Create vMCP').first())
				.not.toBeInTheDocument();
			expect(create).not.toHaveBeenCalled();
		});

		it('drops vMCP creation when the create dialog is cancelled', async () => {
			const tokenSlack = createMCPCatalogEntry({
				id: 'entry-slack-create-dismiss',
				name: 'Token Slack',
				manifest: {
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			mockEntryDetails(tokenSlack);
			const create = vi.fn();
			worker.use(
				http.post('/api/vmcps', () => {
					create();
					return HttpResponse.json({});
				})
			);
			await renderDesigner([componentEntry, tokenSlack]);

			const { el } = await pressCard(panelCard('Token Slack'), 26);
			const to = centerOf(await page.getByRole('button', { name: /Create New vMCP/ }).element());
			pointer(el, 'pointermove', 26, to);
			await tick();
			pointer(el, 'pointerup', 26, to);

			await page.getByRole('button', { name: 'Cancel' }).click();

			await expect
				.element(page.getByRole('dialog').getByText('Create vMCP').first())
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.not.toBeInTheDocument();
			expect(create).not.toHaveBeenCalled();
		});

		it.each([true, false])(
			'preserves toolSearch=%s through deferred component configuration',
			async (toolSearch) => {
				const tokenSlack = createMCPCatalogEntry({
					id: 'entry-slack-create-next',
					name: 'Token Slack',
					manifest: {
						shortDescription: 'Team chat',
						toolPreview: Array.from({ length: 51 }, (_, index) => ({
							id: `tool_${index}`,
							name: `tool_${index}`
						})),
						config: [
							{
								key: 'API_TOKEN',
								name: 'API token',
								description: 'Token',
								required: true,
								sensitive: false,
								value: '',
								usage: 'env'
							}
						]
					}
				});
				mockEntryDetails(tokenSlack);
				const create = vi.fn();
				worker.use(
					http.get('/api/mcp-server-binding-secrets', () =>
						HttpResponse.json({ items: [{ name: 'token-secret', keys: ['token'] }] })
					),
					http.post('/api/vmcps', async ({ request }) => {
						const manifest = (await request.json()) as VMCPManifest;
						create(manifest);
						return HttpResponse.json(createVMCP({ ...manifest, id: 'vmcp-created' }, [tokenSlack]));
					})
				);
				await renderDesigner([componentEntry, tokenSlack], undefined, { kubernetes: true });

				const { el } = await pressCard(panelCard('Token Slack'), 25);
				const to = centerOf(await page.getByRole('button', { name: /Create New vMCP/ }).element());
				pointer(el, 'pointermove', 25, to);
				await tick();
				pointer(el, 'pointerup', 25, to);

				const dialog = page.getByRole('dialog').filter({ hasText: 'Create vMCP' });
				await expect.element(dialog.getByText('Create vMCP').first()).toBeVisible();
				await dialog.getByLabelText(/^Name/).fill('Chat Gateway');
				await dialog.getByLabelText(/^Description/).fill('Held until configuration');
				await dialog.getByRole('button', { name: 'Create', exact: true }).click();
				await expect
					.element(page.getByRole('heading', { name: 'Enable tool search?' }))
					.toBeVisible();
				expect(create).not.toHaveBeenCalled();
				await page
					.getByRole('button', {
						name: toolSearch ? 'Enable tool search' : 'Keep direct tools',
						exact: true
					})
					.click();

				await expect
					.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
					.toBeVisible();
				await expect.element(page.getByCSS('#secret-binding-source-API_TOKEN')).toBeVisible();
				expect(create).not.toHaveBeenCalled();
				await page.getByCSS('#fixed-API_TOKEN').fill('secret');
				await page.getByRole('button', { name: 'Next' }).click();

				await vi.waitFor(() => expect(create).toHaveBeenCalledOnce());
				expect(create.mock.calls[0][0]).toMatchObject({
					displayName: 'Chat Gateway',
					description: 'Held until configuration',
					toolSearch
				});
				expect(componentsFrom(create.mock.calls[0][0])[0]).toMatchObject({
					mcpServerCatalogEntryID: tokenSlack.id,
					configuration: [{ key: 'API_TOKEN', policy: 'fixed', value: 'secret' }]
				});
				await expect.element(dialog.getByText('Create vMCP').first()).not.toBeInTheDocument();
			}
		);

		it('keeps the configuration draft when creation fails and retries it', async () => {
			const tokenSlack = createMCPCatalogEntry({
				id: 'entry-slack-create-retry',
				name: 'Token Slack',
				manifest: {
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
			mockEntryDetails(tokenSlack);
			const create = vi.fn();
			worker.use(
				http.post('/api/vmcps', async ({ request }) => {
					const manifest = (await request.json()) as VMCPManifest;
					create(manifest);
					if (create.mock.calls.length === 1) {
						return new HttpResponse(null, { status: 500 });
					}
					return HttpResponse.json(createVMCP({ ...manifest, id: 'vmcp-created' }, [tokenSlack]));
				})
			);
			await renderDesigner([componentEntry, tokenSlack]);

			const { el } = await pressCard(panelCard('Token Slack'), 29);
			const to = centerOf(await page.getByRole('button', { name: /Create New vMCP/ }).element());
			pointer(el, 'pointermove', 29, to);
			await tick();
			pointer(el, 'pointerup', 29, to);

			const dialog = page.getByRole('dialog').filter({ hasText: 'Create vMCP' });
			await dialog.getByLabelText(/^Name/).fill('Chat Gateway');
			await dialog.getByLabelText(/^Description/).fill('Held until configuration');
			await dialog.getByRole('button', { name: 'Create', exact: true }).click();
			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.toBeVisible();
			await page.getByCSS('#fixed-API_TOKEN').fill('secret');
			await page.getByRole('button', { name: 'Next' }).click();

			const configuration = page.getByRole('dialog').filter({ hasText: 'Configure Token Slack' });
			await expect
				.element(configuration.getByRole('alert'))
				.toHaveTextContent('Failed to create vMCP.');
			await expect.element(page.getByCSS('#fixed-API_TOKEN')).toHaveValue('secret');
			await expect
				.element(page.getByRole('heading', { name: /Configure Token Slack/ }))
				.toBeVisible();

			await page.getByRole('button', { name: 'Next' }).click();
			await vi.waitFor(() => expect(create).toHaveBeenCalledTimes(2));
			expect(create.mock.calls[1][0]).toMatchObject({
				displayName: 'Chat Gateway',
				description: 'Held until configuration'
			});
			expect(componentsFrom(create.mock.calls[1][0])[0]).toMatchObject({
				configuration: [{ key: 'API_TOKEN', policy: 'fixed', value: 'secret' }]
			});
		});

		it('keeps catalog policies the configuration dialog omits when creating a vMCP', async () => {
			const regional = createMCPCatalogEntry({
				id: 'entry-regional',
				name: 'Regional',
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
						},
						{
							key: 'REGION',
							name: 'Region',
							description: 'Deployment region',
							required: true,
							sensitive: false,
							value: 'us-east-1',
							usage: 'env'
						},
						{
							key: 'SECRET',
							name: 'Secret',
							description: 'Redacted catalog secret',
							required: true,
							sensitive: true,
							value: '******',
							usage: 'env'
						}
					]
				}
			});
			mockEntryDetails(regional);
			const create = vi.fn();
			worker.use(
				http.post('/api/vmcps', async ({ request }) => {
					const manifest = (await request.json()) as VMCPManifest;
					create(manifest);
					return HttpResponse.json(createVMCP({ ...manifest, id: 'vmcp-created' }, [regional]));
				})
			);
			await renderDesigner([componentEntry, regional]);

			const { el } = await pressCard(panelCard('Regional'), 27);
			const to = centerOf(await page.getByRole('button', { name: /Create New vMCP/ }).element());
			pointer(el, 'pointermove', 27, to);
			await tick();
			pointer(el, 'pointerup', 27, to);

			await page.getByRole('button', { name: 'Create', exact: true }).click();
			await expect.element(page.getByRole('heading', { name: /Configure Regional/ })).toBeVisible();
			await expect
				.element(page.getByRole('combobox', { name: 'Region policy' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('combobox', { name: 'Secret policy' }))
				.not.toBeInTheDocument();
			await page
				.getByRole('combobox', { name: 'API token policy' })
				.selectOptions('Provided at connection');
			await page.getByRole('button', { name: 'Next' }).click();

			await vi.waitFor(() => expect(create).toHaveBeenCalledOnce());
			expect(componentsFrom(create.mock.calls[0][0])[0].configuration).toEqual([
				{ key: 'API_TOKEN', policy: 'userAllowed' },
				{ key: 'REGION', policy: 'fixed', value: 'us-east-1' },
				{ key: 'SECRET', policy: 'fixed' }
			]);
		});

		it('leaves the vMCP alone when Escape cancels the drag before release', async () => {
			const vmcp = createIssueTrackerVMcp();
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			await renderDesigner([componentEntry, slack], vmcp);

			const { el, to } = await dragSlackOntoVMcp(14);
			await userEvent.keyboard('{Escape}');
			pointer(el, 'pointerup', 14, to);
			await tick();

			expect(update).not.toHaveBeenCalled();
			await expect.element(page.getByCSS('.vmcp-drop-target')).not.toBeInTheDocument();
		});

		it('opens the server details when the press never travels far enough to drag', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry, slack], vmcp);

			const { el, from } = await pressCard(panelCard('Slack'), 15);
			pointer(el, 'pointerup', 15, from);

			await expect.element(page.getByRole('dialog').first()).toBeVisible();
			await vi.waitFor(() => expect(listSlackServers).toHaveBeenCalled());
		});

		it('does not open create when a new-entry drag attempt is released while loading', async () => {
			const vmcp = createIssueTrackerVMcp();
			queueToolSetupForCreatedVMcp('other-vmcp');
			await renderDesigner([componentEntry, slack], vmcp);

			await expect.element(page.getByRole('status', { name: 'Setting up tools' })).toBeVisible();

			const { el, from } = await pressCard(
				page.getByRole('button', { name: /Create a new entry/ }),
				22
			);
			const to = { x: from.x + 40, y: from.y + 40 };
			pointer(el, 'pointermove', 22, to);
			await tick();
			pointer(el, 'pointerup', 22, to);
			await tick();

			await expect.element(page.getByRole('dialog')).not.toBeInTheDocument();
		});
	});

	describe('graph canvas', () => {
		it('draws the vMCP with its servers', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);

			await expect.element(componentBlock()).toBeVisible();
		});

		it('offers vMCP creation on the canvas while nothing is selected', async () => {
			await renderDesigner([componentEntry]);

			await expect.element(page.getByRole('button', { name: /Create New vMCP/ })).toBeVisible();
			await expect.element(page.getByCSS('[data-vmcp-world]')).not.toBeInTheDocument();
			await expect
				.element(page.getByText('Issue Tracker vMCP', { exact: true }))
				.not.toBeInTheDocument();
		});

		it('offers deleting the selected vMCP from the canvas toolbar', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);

			await page.getByRole('button', { name: 'Delete vMCP' }).click();

			await expect.element(page.getByText(/Are you sure you want to delete/)).toBeVisible();
		});

		it('offers audit, usage, and delete actions from the vMCP card menu', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);

			await page.getByRole('button', { name: 'Actions for Issue Tracker vMCP' }).click();

			const auditLogs = page.getByRole('link', { name: 'View Audit Logs' });
			const usage = page.getByRole('link', { name: 'View Usage' });
			await expect.element(auditLogs).toBeVisible();
			await expect.element(usage).toBeVisible();
			await expect.element(auditLogs).toHaveAttribute('href', `/audit-logs?mcp_id=${vmcp.id}`);
			await expect.element(usage).toHaveAttribute('href', `/usage?mcp_id=${vmcp.id}`);

			await page.getByRole('button', { name: 'Delete', exact: true }).click();
			await expect.element(page.getByText(/Are you sure you want to delete/)).toBeVisible();
		});

		it('zooms the world from the toolbar', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);
			const world = page.getByCSS('[data-vmcp-world]');
			await expect.element(world).toBeInTheDocument();
			const before = (await world.element()).getAttribute('style') ?? '';

			await page.getByRole('button', { name: 'Zoom in' }).click();
			await tick();

			const after = (await world.element()).getAttribute('style') ?? '';
			expect(after).not.toBe(before);
			expect(after).toContain('scale(');
		});

		it('lets a non-admin connect to an admin-created vMCP without deleting it', async () => {
			await renderDesigner([componentEntry], orgVMcp(), { groups: [Group.USER] });

			await expectViewTabs(['Designer', 'Inspector']);
			const connect = page.getByRole('button', { name: 'Connect', exact: true });
			await expect.element(connect).toBeVisible();
			await expect.element(connect).toBeEnabled();
			await expect
				.element(page.getByRole('button', { name: 'Actions for Issue Tracker vMCP' }))
				.not.toBeInTheDocument();
		});

		it('lets a readonly admin inspect an admin-created vMCP without deleting or editing it', async () => {
			await renderDesigner([componentEntry], orgVMcp(), { groups: [Group.AUDITOR] });

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
			await expect
				.element(page.getByRole('button', { name: 'Delete vMCP' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Hide MCP Servers' }))
				.not.toBeInTheDocument();
			const connect = page.getByRole('button', { name: 'Connect', exact: true });
			await expect.element(connect).toBeVisible();
			await expect.element(connect).toBeEnabled();

			await page.getByRole('button', { name: 'Actions for Issue Tracker vMCP' }).click();
			await expect
				.element(page.getByRole('button', { name: 'Edit Details', exact: true }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Delete', exact: true }))
				.not.toBeInTheDocument();
			await page.getByCSS('#click-catch').click();

			await componentBlock().click();
			await expect.element(page.getByRole('button', { name: 'View Tools' })).toBeVisible();
			await expect.element(page.getByRole('button', { name: 'View Configuration' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Modify Tools' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Change Configuration' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Remove GitHub' }))
				.not.toBeInTheDocument();
		});

		it('lets a Read-Only Admin view shared vMCP details without an edit or Reset action', async () => {
			await renderDesigner([componentEntry], orgVMcp(), {
				groups: [Group.USER, Group.ADMIN_READONLY]
			});

			await page.getByRole('button', { name: 'Actions for Issue Tracker vMCP' }).click();
			await expect.element(page.getByRole('link', { name: 'View Audit Logs' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Reset', exact: true }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Edit Details', exact: true }))
				.not.toBeInTheDocument();
			await page.getByRole('button', { name: 'View Details', exact: true }).click();
			const details = page.getByRole('dialog').filter({ hasText: 'Tool search' });
			await expect.element(details.getByRole('heading', { name: 'View Details' })).toBeVisible();
			await expect
				.element(details.getByRole('textbox', { name: /Name/ }))
				.toHaveValue('Issue Tracker vMCP');
			await expect.element(details.getByRole('textbox', { name: /Name/ })).toBeDisabled();
			await expect.element(details.getByRole('textbox', { name: /Description/ })).toBeDisabled();
			await expect.element(details.getByRole('checkbox', { name: 'Tool search' })).toBeDisabled();
			await expect.element(details.getByRole('button', { name: 'Save' })).not.toBeInTheDocument();
		});

		it.each([
			{ role: 'Read-Only Admin', group: Group.ADMIN_READONLY, canReadPresence: true },
			{ role: 'Auditor', group: Group.AUDITOR, canReadPresence: false }
		])('shows component configuration policies to $role', async ({ group, canReadPresence }) => {
			const entry: MCPCatalogEntry = {
				...componentEntry,
				manifest: {
					...componentEntry.manifest,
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
							key: 'CATALOG_TOKEN',
							name: 'Catalog token',
							description: 'Catalog-provided token',
							required: true,
							sensitive: true,
							static: true,
							value: '',
							usage: 'env'
						},
						{
							key: 'REGION',
							name: 'Region',
							description: 'Deployment region',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			};
			const vmcp = {
				...orgVMcp(),
				components: [
					createVMCPComponent(entry, {
						configuration: [
							{ key: 'API_TOKEN', policy: 'fixed' },
							{ key: 'REGION', policy: 'fixed' }
						]
					})
				]
			} satisfies VMCP;
			const presence = vi.fn();
			worker.use(
				http.get(
					`/api/vmcps/${vmcp.id}/components/${vmcp.components[0].id}/configuration-presence`,
					() => {
						presence();
						return HttpResponse.json({ configuredFields: ['API_TOKEN', 'REGION'] });
					}
				)
			);
			const reveal = vi.spyOn(UserService, 'revealVMCP');
			await renderDesigner([entry], vmcp, { groups: [Group.USER, group] });

			await componentBlock().click();
			await expect
				.element(page.getByRole('button', { name: 'Change Configuration' }))
				.not.toBeInTheDocument();
			await page.getByRole('button', { name: 'View Configuration' }).click();

			const configuration = page
				.getByRole('dialog')
				.filter({ hasText: 'Configuration for GitHub' });
			await expect
				.element(configuration.getByRole('heading', { name: 'View GitHub' }))
				.toBeVisible();
			const policy = configuration.getByRole('combobox', { name: 'API token policy' });
			await expect.element(policy).toBeDisabled();
			await expect.element(policy).toHaveValue('fixed');
			expect(
				configuration.getByText('Configured (hidden)', { exact: true }).elements()
			).toHaveLength(canReadPresence ? 3 : 1);
			const region = configuration.getByCSS('#fixed-REGION');
			if (canReadPresence) {
				await expect.element(region).not.toBeInTheDocument();
			} else {
				await expect.element(region).toBeDisabled();
				await expect.element(region).toHaveValue('');
			}
			await expect
				.element(configuration.getByRole('button', { name: 'Reveal' }))
				.not.toBeInTheDocument();
			await expect
				.element(configuration.getByRole('button', { name: 'Save' }))
				.not.toBeInTheDocument();
			expect(presence).toHaveBeenCalledTimes(canReadPresence ? 1 : 0);
			expect(reveal).not.toHaveBeenCalled();
		});

		it('shows component name and tool prefix as read-only', async () => {
			await renderDesigner([componentEntry], orgVMcp(), { groups: [Group.ADMIN_READONLY] });

			await componentBlock().click();
			await page.getByRole('button', { name: 'View Details' }).click();

			const details = page.getByRole('dialog').filter({ hasText: 'Tool name prefix' });
			await expect.element(details.getByRole('heading', { name: 'View Details' })).toBeVisible();
			await expect.element(details.getByRole('textbox', { name: 'Name *' })).toHaveValue('GitHub');
			await expect
				.element(details.getByRole('textbox', { name: 'Tool name prefix' }))
				.toHaveValue('github_');
			await expect.element(details.getByRole('textbox', { name: 'Name *' })).toBeDisabled();
			await expect
				.element(details.getByRole('textbox', { name: 'Tool name prefix' }))
				.toBeDisabled();
			await expect.element(details.getByRole('button', { name: 'Save' })).not.toBeInTheDocument();
		});

		it('shows an admin a catalog-synced vMCP as read-only', async () => {
			const vmcp = { ...orgVMcp(), sourceURL: 'https://github.com/example/catalog' };
			await renderDesigner([componentEntry], vmcp);

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
			await expect
				.element(
					page
						.getByRole('heading', { level: 1 })
						.getByRole('button', { name: 'Synced from catalog' })
				)
				.toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Connect', exact: true }))
				.toBeEnabled();
			await expect
				.element(page.getByRole('button', { name: 'Hide MCP Servers' }))
				.not.toBeInTheDocument();
			await expect.element(page.getByPlaceholder('Search MCP servers...')).not.toBeInTheDocument();

			await page.getByRole('button', { name: 'Actions for Issue Tracker vMCP' }).click();
			await expect
				.element(page.getByRole('button', { name: 'Delete', exact: true }))
				.not.toBeInTheDocument();
			await page.getByCSS('#click-catch').click();

			await componentBlock().click();
			await expect.element(page.getByRole('button', { name: 'View Tools' })).toBeVisible();
			await expect.element(page.getByRole('button', { name: 'View Configuration' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Modify Tools' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Change Configuration' }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Remove GitHub' }))
				.not.toBeInTheDocument();
		});

		it('opens profiles as readonly for a catalog-synced vMCP', async () => {
			(appPage.url as URL).searchParams.set('view', 'profiles');
			const vmcp = { ...orgVMcp(), sourceURL: 'https://github.com/example/catalog' };
			await renderDesigner([componentEntry], vmcp);

			await expect
				.element(page.getByRole('button', { name: 'Create profile', exact: true }))
				.not.toBeInTheDocument();
			await page.getByRole('button', { name: 'View default' }).click();
			await expect.element(page.getByRole('heading', { name: 'View profile' })).toBeVisible();
			await expect
				.element(page.getByPlaceholder('ex. Marketing, Engineering, etc.'))
				.toBeDisabled();
			await expect
				.element(page.getByRole('button', { name: 'Save changes' }))
				.not.toBeInTheDocument();
		});

		it('keeps edit controls for a non-admin owner', async () => {
			await renderDesigner([componentEntry], personalVMcp(), { groups: [Group.USER] });

			await expectViewTabs(['Designer', 'Inspector']);
			await expect.element(page.getByRole('button', { name: 'Delete vMCP' })).toBeVisible();
			const connect = page.getByRole('button', { name: 'Connect', exact: true });
			await expect.element(connect).toBeVisible();
			await expect.element(connect).toBeEnabled();
			await expect.element(page.getByRole('button', { name: 'Hide MCP Servers' })).toBeVisible();
			await page.getByRole('button', { name: 'Actions for Issue Tracker vMCP' }).click();
			await expect
				.element(page.getByRole('button', { name: 'Edit Details', exact: true }))
				.toBeVisible();
		});

		it('does not pan when dragging from a vMCP card', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);
			const world = await page.getByCSS('[data-vmcp-world]').element();
			const before = world.getAttribute('style');
			const card = await page.getByCSS('[data-vmcp-node]').element();
			card.dispatchEvent(
				new PointerEvent('pointerdown', {
					bubbles: true,
					cancelable: true,
					clientX: 40,
					clientY: 40,
					button: 0,
					pointerId: 7
				})
			);
			card.dispatchEvent(
				new PointerEvent('pointermove', {
					bubbles: true,
					cancelable: true,
					clientX: 120,
					clientY: 90,
					button: 0,
					pointerId: 7
				})
			);
			await tick();
			expect(world.getAttribute('style')).toBe(before);
		});
	});

	describe('view tabs', () => {
		it('shows Designer and Inspector for the owner of a personal vMCP', async () => {
			await renderDesigner([componentEntry], personalVMcp(), { groups: [Group.USER] });

			await expectViewTabs(['Designer', 'Inspector']);
		});

		it('also shows Profiles when the personal owner is an admin', async () => {
			await renderDesigner([componentEntry], personalVMcp());

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
		});

		it('shows Designer, Profiles, and Inspector for an admin on a non-personal vMCP', async () => {
			await renderDesigner([componentEntry], orgVMcp());

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
		});

		it('shows Designer and Inspector for a non-admin on a non-personal vMCP', async () => {
			await renderDesigner([componentEntry], orgVMcp(), { groups: [Group.USER] });

			await expectViewTabs(['Designer', 'Inspector']);
		});

		it("hides all tabs for a viewer of someone else's personal vMCP", async () => {
			await renderDesigner([componentEntry], personalVMcp('someone-else'), {
				groups: [Group.USER]
			});

			await expectViewTabs([]);
		});

		it("hides all tabs for an admin viewing someone else's personal vMCP", async () => {
			await renderDesigner([componentEntry], personalVMcp('someone-else'));

			await expectViewTabs([]);
		});

		it('shows Designer, Profiles, and Inspector for a readonly admin on a non-personal vMCP', async () => {
			await renderDesigner([componentEntry], orgVMcp(), { groups: [Group.AUDITOR] });

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
		});

		it('opens profiles as readonly for Read-Only Admin', async () => {
			(appPage.url as URL).searchParams.set('view', 'profiles');
			await renderDesigner([componentEntry], orgVMcp(), { groups: [Group.ADMIN_READONLY] });

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
			await expect
				.element(page.getByRole('button', { name: 'Create profile', exact: true }))
				.not.toBeInTheDocument();
			await page.getByRole('button', { name: 'View default' }).click();
			await expect.element(page.getByRole('heading', { name: 'View profile' })).toBeVisible();
			await expect
				.element(page.getByPlaceholder('ex. Marketing, Engineering, etc.'))
				.toBeDisabled();
			await expect
				.element(page.getByRole('button', { name: 'Save changes' }))
				.not.toBeInTheDocument();
			await expect.element(page.getByRole('button', { name: /^Delete / })).not.toBeInTheDocument();
		});
		it('keeps the inspector available on a Read-Only Admin user’s personal vMCP', async () => {
			await renderDesigner([componentEntry], personalVMcp(), {
				groups: [Group.ADMIN_READONLY]
			});

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
		});
	});

	// Preconfigured OAuth is in the settings of each remote component of a shared vMCP: one account that
	// everyone who uses the vMCP, users and agents, connects upstream as.
	describe('preconfigured OAuth in component settings', () => {
		const remoteEntry = createMCPCatalogEntry({
			id: 'entry-remote',
			name: 'Remote Server',
			runtime: 'remote',
			manifest: {
				remoteConfig: { fixedURL: 'https://example.com/mcp' },
				config: [
					{
						key: 'API_KEY',
						name: 'API key',
						description: 'Key',
						required: true,
						sensitive: false,
						value: '',
						usage: 'header'
					}
				]
			}
		});
		const componentID = `component-${remoteEntry.id}`;
		const oauthPath = `/api/vmcps/vmcp-1/components/${componentID}/preconfigured-oauth`;

		function remoteVMcp(overrides: Partial<VMCP> = {}) {
			return createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Remote vMCP',
					components: [
						createVMCPComponent(remoteEntry, {
							configuration: [{ key: 'API_KEY', policy: 'userAllowed' }]
						})
					],
					...overrides
				},
				[remoteEntry]
			);
		}

		function mockOAuthState(state = 'needs_authorization') {
			const read = vi.fn();
			worker.use(
				http.get(oauthPath, () => {
					read();
					return HttpResponse.json({ vmcpID: 'vmcp-1', componentID, state });
				})
			);
			return read;
		}

		const remoteBlock = () => page.getByRole('button', { name: 'Remote Server', exact: true });
		const oauthDialog = () =>
			page
				.getByRole('dialog')
				.filter({ has: page.getByRole('heading', { name: 'Preconfigured OAuth' }) });

		it("opens the OAuth of a remote component from the component's settings", async () => {
			const read = mockOAuthState();
			await renderDesigner([remoteEntry], remoteVMcp());

			await remoteBlock().click();
			await page.getByRole('button', { name: 'Manage OAuth' }).click();

			await expect
				.element(oauthDialog().getByText('Not authorized', { exact: true }))
				.toBeVisible();
			expect(read).toHaveBeenCalled();
		});

		it('keeps the OAuth changeable on a catalog-synced vMCP', async () => {
			mockOAuthState();
			await renderDesigner(
				[remoteEntry],
				remoteVMcp({ sourceURL: 'https://github.com/example/catalog' })
			);

			await remoteBlock().click();
			// The manifest is read-only, but preconfigured OAuth is kept outside it.
			await expect.element(page.getByRole('button', { name: 'View Tools' })).toBeVisible();
			await page.getByRole('button', { name: 'Manage OAuth' }).click();
			await expect
				.element(oauthDialog().getByRole('button', { name: 'Authorize', exact: true }))
				.toBeEnabled();
		});

		it.each([
			{ name: 'an auditor', groups: [Group.USER, Group.AUDITOR] },
			{ name: 'a read-only admin', groups: [Group.USER, Group.ADMIN_READONLY] }
		])('offers $name the OAuth to view, not manage', async ({ groups }) => {
			mockOAuthState('authorized');
			await renderDesigner([remoteEntry], remoteVMcp(), { groups });

			await remoteBlock().click();
			await expect
				.element(page.getByRole('button', { name: 'Manage OAuth' }))
				.not.toBeInTheDocument();
			await page.getByRole('button', { name: 'View OAuth' }).click();
			// Which buttons the dialog shows each role is tested in VMcpComponentOAuth.svelte.spec.ts.
			await expect.element(oauthDialog().getByText('Authorized', { exact: true })).toBeVisible();
		});

		it('offers no OAuth for a component that is not remote', async () => {
			const read = mockOAuthState();
			await renderDesigner([componentEntry], orgVMcp());

			await componentBlock().click();
			await expect.element(page.getByRole('button', { name: 'Modify Tools' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Manage OAuth' }))
				.not.toBeInTheDocument();
			expect(read).not.toHaveBeenCalled();
		});

		it('offers no OAuth on a personal vMCP', async () => {
			const read = mockOAuthState();
			await renderDesigner([remoteEntry], remoteVMcp({ userID: getProfileResponse.id }));

			await remoteBlock().click();
			await expect.element(page.getByRole('button', { name: 'Modify Tools' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Manage OAuth' }))
				.not.toBeInTheDocument();
			expect(read).not.toHaveBeenCalled();
		});

		it('offers no OAuth to a user who is neither an administrator nor an auditor', async () => {
			const read = mockOAuthState();
			const vmcp = remoteVMcp();
			// A user opens a shared component only to view the tools it was set up with.
			vmcp.components[0].toolOverrides = [{ name: 'search', enabled: true }];
			(appPage.url as URL).searchParams.set('component', componentID);
			(appPage.url as URL).searchParams.set('settings', 'oauth');
			await renderDesigner([remoteEntry], vmcp, { groups: [Group.USER] });

			// A link to the OAuth opens nothing.
			await vi.waitFor(() => expect((appPage.url as URL).searchParams.get('component')).toBeNull());
			await remoteBlock().click();
			await expect.element(page.getByRole('button', { name: 'View Tools' })).toBeVisible();
			await expect.element(page.getByRole('button', { name: /OAuth/ })).not.toBeInTheDocument();
			expect(read).not.toHaveBeenCalled();
		});

		it("opens the component's OAuth a link from the agent page names, and drops the link when closed", async () => {
			mockOAuthState();
			(appPage.url as URL).searchParams.set('component', componentID);
			(appPage.url as URL).searchParams.set('settings', 'oauth');
			await renderDesigner([remoteEntry], remoteVMcp());

			await expect
				.element(oauthDialog().getByText('Not authorized', { exact: true }))
				.toBeVisible();
			await userEvent.keyboard('{Escape}');
			await expect.element(oauthDialog()).not.toBeInTheDocument();
			await vi.waitFor(() => {
				expect((appPage.url as URL).searchParams.get('component')).toBeNull();
				expect((appPage.url as URL).searchParams.get('settings')).toBeNull();
			});
		});

		it("opens the component's configuration a link from the agent page names", async () => {
			(appPage.url as URL).searchParams.set('component', componentID);
			(appPage.url as URL).searchParams.set('settings', 'configuration');
			await renderDesigner([remoteEntry], remoteVMcp());

			const configuration = page.getByRole('dialog', { name: 'Supply Configuration' });
			await expect
				.element(configuration.getByRole('heading', { name: 'Configure Remote Server' }))
				.toBeVisible();
			await expect
				.element(configuration.getByRole('combobox', { name: 'API key policy' }))
				.toHaveValue('userAllowed');
		});

		it('drops a link to a component the vMCP does not have', async () => {
			(appPage.url as URL).searchParams.set('component', 'component-gone');
			(appPage.url as URL).searchParams.set('settings', 'oauth');
			await renderDesigner([remoteEntry], remoteVMcp());

			await vi.waitFor(() => expect((appPage.url as URL).searchParams.get('component')).toBeNull());
			await expect.element(page.getByCSS('dialog[open]')).not.toBeInTheDocument();
		});
	});

	describe('when the viewer is not an admin or owner', () => {
		const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack' });

		function sharedVMcp(overrides?: ToolOverride[]) {
			const vmcp = createIssueTrackerVMcp(overrides);
			vmcp.userID = 'someone-else';
			return vmcp;
		}

		it('hides delete, view tabs, and the MCP Servers sidebar while disabling connect', async () => {
			await renderDesigner([componentEntry, slack], sharedVMcp(), { groups: [Group.USER] });

			await expect
				.element(page.getByRole('button', { name: 'Delete vMCP' }))
				.not.toBeInTheDocument();
			await expectViewTabs([]);
			await expect
				.element(page.getByRole('button', { name: 'Hide MCP Servers' }))
				.not.toBeInTheDocument();
			await expect.element(page.getByPlaceholder('Search MCP servers...')).not.toBeInTheDocument();
			const connect = page.getByRole('button', { name: 'Connect', exact: true });
			await expect.element(connect).toBeVisible();
			await expect.element(connect).toBeDisabled();
		});

		it('does not open a component that has no stored tool overrides', async () => {
			const entry = createMCPCatalogEntry({
				id: 'entry-github',
				name: 'GitHub',
				manifest: {
					toolPreview: componentEntry.manifest.toolPreview,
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
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					userID: 'someone-else',
					components: [
						createVMCPComponent(entry, {
							toolPrefix: 'github_',
							configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
						})
					]
				},
				[entry]
			);
			const componentId = vmcp.components[0].id;
			const preview = vi.fn();
			worker.use(
				http.post(`/api/vmcps/${vmcp.id}/components/${componentId}/generate-tool-previews`, () => {
					preview();
					return HttpResponse.json({ message: 'forbidden' }, { status: 403 });
				})
			);

			await renderDesigner([entry], vmcp, { groups: [Group.USER] });

			await expect.element(page.getByText('GitHub', { exact: true }).first()).toBeVisible();
			await expect.element(page.getByText('All tools enabled by default')).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'GitHub', exact: true }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'View Tools' }))
				.not.toBeInTheDocument();
			expect(preview).not.toHaveBeenCalled();
		});

		it('opens stored tool overrides without requesting discovery', async () => {
			const vmcp = sharedVMcp(toolOverrides);
			const componentId = vmcp.components[0].id;
			const preview = vi.fn();
			const oauth = vi.fn();
			worker.use(
				http.post(`/api/vmcps/${vmcp.id}/components/${componentId}/generate-tool-previews`, () => {
					preview();
					return HttpResponse.json({ message: 'forbidden' }, { status: 403 });
				}),
				http.post(
					`/api/vmcps/${vmcp.id}/components/${componentId}/generate-tool-previews/oauth-url`,
					() => {
						oauth();
						return HttpResponse.json({ oauthURL: 'https://oauth.example/authorize' });
					}
				)
			);

			await renderDesigner([componentEntry], vmcp, { groups: [Group.USER] });
			await componentBlock().click();
			await page.getByRole('button', { name: 'View Tools' }).click();

			const editor = page.getByRole('dialog').filter({ hasText: 'They cannot be changed here.' });
			await expect
				.element(editor.getByRole('heading', { name: 'View GitHub Tools' }))
				.toBeVisible();
			await expect.element(editor.getByText('github_create_issue')).toBeVisible();
			await expect.element(editor.getByText('github_list_issues')).toBeVisible();
			await expect
				.element(page.getByRole('link', { name: 'Authenticate' }))
				.not.toBeInTheDocument();
			expect(preview).not.toHaveBeenCalled();
			expect(oauth).not.toHaveBeenCalled();
		});

		it('leaves a component without stored overrides closed and omits the card menu', async () => {
			await renderDesigner([componentEntry], sharedVMcp(), { groups: [Group.USER] });

			// Viewers cannot edit details, so clicking the title does not open the dialog.
			await page
				.getByCSS('[data-vmcp-canvas]')
				.getByText('Issue Tracker vMCP', { exact: true })
				.click();
			await expect
				.element(page.getByRole('heading', { name: 'Edit Details' }))
				.not.toBeInTheDocument();

			await expect.element(page.getByText('GitHub', { exact: true }).first()).toBeVisible();
			await expect.element(componentBlock()).not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'View Tools' }))
				.not.toBeInTheDocument();

			await expect
				.element(page.getByRole('button', { name: 'Actions for Issue Tracker vMCP' }))
				.not.toBeInTheDocument();
		});

		it('stays on the graph when the URL asks for profiles', async () => {
			(appPage.url as URL).searchParams.set('view', 'profiles');
			await renderDesigner([componentEntry], sharedVMcp(), { groups: [Group.USER] });

			await expect.element(page.getByText('GitHub').first()).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Create profile', exact: true }))
				.not.toBeInTheDocument();
			await expectViewTabs([]);
		});
	});

	describe('tester view', () => {
		it('resumes the Test connection after returning from administrator OAuth', async () => {
			const vmcp = createIssueTrackerVMcp();
			(appPage.url as URL).searchParams.set('inspector', vmcp.id);
			await renderDesigner([componentEntry], vmcp);

			await expect.element(page.getByRole('button', { name: 'Continue' })).toBeVisible();
			await expect.element(page.getByCSS('#connect-to-vmcp-dialog')).not.toBeVisible();
		});

		it('connects through the exact vMCP instance', async () => {
			const connect = vi.fn();
			const instance: VMCPInstance = {
				id: 'vmcpi1-tester-instance',
				vmcpID: 'vmcp-1',
				userID: createMockProfile().id,
				created: '2026-09-15T00:00:00Z',
				status: { configured: true }
			};
			worker.use(
				http.post('/mcp-connect/:id', ({ params }) => {
					connect(params.id);
					return new HttpResponse(null, { status: 500 });
				})
			);
			(appPage.url as URL).searchParams.set('view', 'inspector');

			await renderDesigner([componentEntry], createIssueTrackerVMcp(), {
				instances: [instance]
			});

			await vi.waitFor(() => expect(connect).toHaveBeenCalledWith(instance.id));
		});

		it('shows Designer, Profiles, and Inspector tabs for an admin on a non-personal vMCP', async () => {
			await renderDesigner([componentEntry], orgVMcp());

			await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
		});

		it('shows the launch notice when the vMCP has no instance', async () => {
			(appPage.url as URL).searchParams.set('view', 'inspector');
			await renderDesigner([componentEntry], createIssueTrackerVMcp());

			await expect
				.element(page.getByText('Start your vMCP to use chat and inspect tools.'))
				.toBeVisible();
			await expect.element(page.getByRole('button', { name: 'Start Session' })).toBeVisible();
			await expect.element(page.getByCSS('[data-vmcp-canvas]')).not.toBeInTheDocument();
		});

		it('opens inspector for a non-admin owner without offering profiles', async () => {
			(appPage.url as URL).searchParams.set('view', 'inspector');
			await renderDesigner([componentEntry], personalVMcp(), { groups: [Group.USER] });

			await expect.element(page.getByRole('button', { name: 'Start Session' })).toBeVisible();
			await expectViewTabs(['Designer', 'Inspector']);
			await expect.element(page.getByCSS('[data-vmcp-canvas]')).not.toBeInTheDocument();
		});

		it('opens inspector for a non-admin on a shared vMCP without offering profiles', async () => {
			(appPage.url as URL).searchParams.set('view', 'inspector');
			await renderDesigner([componentEntry], orgVMcp(), { groups: [Group.USER] });

			await expect.element(page.getByRole('button', { name: 'Start Session' })).toBeVisible();
			await expectViewTabs(['Designer', 'Inspector']);
			await expect.element(page.getByCSS('[data-vmcp-canvas]')).not.toBeInTheDocument();
		});

		it.each([
			{ subjectId: getProfileResponse.id, canConnect: true },
			{ subjectId: 'another-user', canConnect: false }
		])(
			'requires a profile grant for a Read-Only Admin to use the shared vMCP Inspector ($canConnect)',
			async ({ subjectId, canConnect }) => {
				const vmcp = orgVMcp();
				vmcp.profiles = [
					{
						name: 'Engineering',
						subjects: [{ type: 'user', id: subjectId }],
						vmcpPermissions: { allowAllComponents: true }
					}
				];
				(appPage.url as URL).searchParams.set('view', 'inspector');
				await renderDesigner([componentEntry], vmcp, {
					groups: [Group.USER, Group.ADMIN_READONLY]
				});

				const startSession = page.getByRole('button', { name: 'Start Session' });
				const graph = page.getByCSS('[data-vmcp-canvas]');
				if (canConnect) {
					await expectViewTabs(['Designer', 'Profiles', 'Inspector']);
					await expect.element(startSession).toBeVisible();
					await expect.element(graph).not.toBeInTheDocument();
				} else {
					await expectViewTabs(['Designer', 'Profiles']);
					await expect.element(startSession).not.toBeInTheDocument();
					await expect.element(graph).toBeInTheDocument();
				}
			}
		);

		it('stays on the graph when a viewer asks for inspector', async () => {
			(appPage.url as URL).searchParams.set('view', 'inspector');
			await renderDesigner([componentEntry], personalVMcp('someone-else'), {
				groups: [Group.USER]
			});

			await expect.element(page.getByText('GitHub').first()).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Start Session' }))
				.not.toBeInTheDocument();
			await expectViewTabs([]);
			await expect.element(page.getByCSS('[data-vmcp-canvas]')).toBeInTheDocument();
		});

		it('refreshes stale vMCP readiness after OAuth so the tester connects without Retry', async () => {
			const vmcp = createIssueTrackerVMcp();
			vmcp.id = 'vmcp1-oauth-tester';
			vmcp.status = { ready: false };
			const instance = {
				id: 'vmcpi-oauth-tester',
				vmcpID: vmcp.id,
				userID: getProfileResponse.id,
				created: vmcp.created,
				status: { configured: true, configurationCheckHash: 'configured' }
			};
			let authenticated = false;
			let created = false;
			let finishRefresh!: () => void;
			const refreshPending = new Promise<void>((resolve) => {
				finishRefresh = resolve;
			});
			const refresh = vi.fn();
			const initialize = vi.fn();

			worker.use(
				http.post('/api/vmcp-instances', () => {
					created = true;
					return HttpResponse.json(instance);
				}),
				http.get('/api/vmcp-instances/:id', () => HttpResponse.json(instance)),
				http.get('/api/vmcp-instances', () =>
					HttpResponse.json({ items: created ? [instance] : [] })
				),
				http.post(`/api/vmcps/${vmcp.id}/launch`, () => HttpResponse.json({})),
				http.get(`/api/vmcps/${vmcp.id}/oauth-url`, () =>
					HttpResponse.json({
						oauthURL: authenticated ? '' : 'https://auth.example.com/authorize'
					})
				),
				http.get(`/api/vmcps/${vmcp.id}`, async () => {
					refresh();
					await refreshPending;
					return HttpResponse.json({ ...vmcp, status: { ready: authenticated } });
				}),
				http.post(`/mcp-connect/${instance.id}`, async ({ request }) => {
					const body = (await request.json()) as {
						id?: number;
						method: string;
						params?: { protocolVersion?: string };
					};
					if (body.method === 'initialize') {
						initialize();
						return HttpResponse.json(
							{
								jsonrpc: '2.0',
								id: body.id,
								result: {
									protocolVersion: body.params?.protocolVersion,
									capabilities: {},
									serverInfo: { name: 'oauth-server', version: '1.0.0' }
								}
							},
							{ headers: { 'Mcp-Session-Id': 'oauth-tester-session' } }
						);
					}
					return new HttpResponse(null, { status: 202 });
				}),
				http.get(`/mcp-connect/${instance.id}`, () => new HttpResponse(null, { status: 405 }))
			);

			(appPage.url as URL).searchParams.set('view', 'inspector');
			(appPage.url as URL).searchParams.set('tab', 'tools');
			await renderDesigner([componentEntry], vmcp);

			await page.getByRole('button', { name: 'Start Session' }).click();
			await page.getByRole('button', { name: 'Continue' }).click();
			await expect.element(page.getByRole('link', { name: 'Authenticate' })).toBeVisible();
			expect(initialize).not.toHaveBeenCalled();

			authenticated = true;
			document.dispatchEvent(new Event('visibilitychange'));

			try {
				await vi.waitFor(() => expect(refresh).toHaveBeenCalledOnce());
				await expect
					.element(page.getByRole('link', { name: 'Authenticate' }))
					.not.toBeInTheDocument();
				await expect
					.element(page.getByRole('heading', { name: 'Server unavailable' }))
					.not.toBeInTheDocument();
				expect(initialize).not.toHaveBeenCalled();
			} finally {
				finishRefresh();
			}

			await expect.element(page.getByText('Status: Connected')).toBeVisible();
			await expect.element(page.getByRole('heading', { name: 'Tools', exact: true })).toBeVisible();
			await expect
				.element(page.getByRole('heading', { name: 'Server unavailable' }))
				.not.toBeInTheDocument();
			expect(initialize).toHaveBeenCalledOnce();
			await expect.element(page.getByCSS('#connect-to-vmcp-dialog')).not.toBeVisible();
		}, 5000);

		it('starts ConnectVMcp initLaunch from the tester Launch button', async () => {
			(appPage.url as URL).searchParams.set('view', 'inspector');
			await renderDesigner([componentEntry], createIssueTrackerVMcp());

			await page.getByRole('button', { name: 'Start Session' }).click();

			await expect
				.element(
					page.getByText('This will begin the initial setup process for this server.', {
						exact: false
					})
				)
				.toBeVisible();
			await expect.element(page.getByRole('button', { name: 'Continue' })).toBeVisible();
		});

		it('opens edit configuration from the tester when the instance is not configured', async () => {
			const vmcp = createIssueTrackerVMcp();
			const latest = createIssueTrackerVMcp();
			const config = [
				{
					key: 'API_TOKEN',
					name: 'API token',
					description: 'Token',
					required: true,
					sensitive: true,
					value: '',
					usage: 'env' as const
				}
			];
			latest.components![0].configuration = [{ key: 'API_TOKEN', policy: 'userAllowed' }];
			latest.components![0].catalogEntry = {
				...latest.components![0].catalogEntry,
				manifest: {
					...latest.components![0].catalogEntry!.manifest,
					config
				}
			};
			const instance: VMCPInstance = {
				id: 'vmcpi-unconfigured',
				vmcpID: vmcp.id,
				userID: getProfileResponse.id,
				created: vmcp.created,
				status: {
					configured: false,
					missingRequiredConfiguration: [`${latest.components![0].id}.API_TOKEN`]
				}
			};
			const getVMcp = vi.fn();
			worker.use(
				http.get(`/api/vmcps/${vmcp.id}`, () => {
					getVMcp();
					return HttpResponse.json(latest);
				}),
				http.post(`/api/vmcp-instances/${instance.id}/reveal`, () =>
					HttpResponse.json({
						components: { [latest.components![0].id!]: { API_TOKEN: '' } }
					})
				)
			);
			(appPage.url as URL).searchParams.set('view', 'inspector');

			await renderDesigner([componentEntry], vmcp, { instances: [instance] });

			await expect
				.element(
					page.getByText('Before you can continue inspecting this vMCP, an update is required.')
				)
				.toBeVisible();
			await page.getByRole('button', { name: 'Update Configuration' }).click();
			await expect.element(page.getByCSS('input[name="API token"]')).toBeVisible();
			await vi.waitFor(() => expect(getVMcp).toHaveBeenCalledOnce());
		});
	});

	describe('back navigation', () => {
		function layoutBackButton() {
			return page.getByRole('button', { name: 'Back', exact: true });
		}

		function profilesBackButton() {
			return page.getByRole('button', { name: 'Back to profiles' });
		}

		it('leaves the designer from the graph', async () => {
			const onBack = vi.fn();
			await renderDesigner([componentEntry], createIssueTrackerVMcp(), { onBack });

			await layoutBackButton().click();
			expect(onBack).toHaveBeenCalledOnce();
		});

		it('leaves the designer from the profiles list', async () => {
			const onBack = vi.fn();
			(appPage.url as URL).searchParams.set('view', 'profiles');
			await renderDesigner([componentEntry], createIssueTrackerVMcp(), { onBack });

			await expect.element(page.getByRole('button', { name: 'Create profile' })).toBeVisible();
			await layoutBackButton().click();
			expect(onBack).toHaveBeenCalledOnce();
		});

		it('returns to the profiles list when creating a profile', async () => {
			const onBack = vi.fn();
			(appPage.url as URL).searchParams.set('view', 'profiles');
			await renderDesigner([componentEntry], createIssueTrackerVMcp(), { onBack });

			await page.getByRole('button', { name: 'Create profile', exact: true }).click();
			await expect.element(page.getByRole('heading', { name: 'Create profile' })).toBeVisible();

			await profilesBackButton().click();
			await expect
				.element(page.getByRole('heading', { name: 'Create profile' }))
				.not.toBeInTheDocument();
			await expect.element(page.getByRole('button', { name: 'Create profile' })).toBeVisible();
			expect(onBack).not.toHaveBeenCalled();

			await layoutBackButton().click();
			expect(onBack).toHaveBeenCalledOnce();
		});

		it('returns to the profiles list when a profile is selected', async () => {
			const onBack = vi.fn();
			(appPage.url as URL).searchParams.set('view', 'profiles');
			await renderDesigner([componentEntry], createIssueTrackerVMcp(), { onBack });

			await page.getByRole('button', { name: 'Edit default' }).click();
			await expect.element(page.getByRole('heading', { name: 'Edit profile' })).toBeVisible();

			await profilesBackButton().click();
			await expect
				.element(page.getByRole('heading', { name: 'Edit profile' }))
				.not.toBeInTheDocument();
			await expect.element(page.getByRole('button', { name: 'Edit default' })).toBeVisible();
			expect(onBack).not.toHaveBeenCalled();

			await layoutBackButton().click();
			expect(onBack).toHaveBeenCalledOnce();
		});
	});

	describe('tool setup handed over from vMCP creation', () => {
		function addToolsDialog() {
			return page.getByRole('heading', { name: 'Add Tools' });
		}

		function configurableGithub() {
			return createMCPCatalogEntry({
				id: 'entry-github',
				name: 'GitHub',
				manifest: {
					toolPreview: componentEntry.manifest.toolPreview,
					config: [
						{
							key: 'API_TOKEN',
							name: 'API token',
							description: 'Token',
							required: true,
							sensitive: false,
							value: '',
							usage: 'env'
						}
					]
				}
			});
		}

		it('opens the tool dialog on the page the new vMCP navigated to', async () => {
			const vmcp = createIssueTrackerVMcp();
			queueToolSetupForCreatedVMcp(vmcp.id);

			await renderDesigner([componentEntry], vmcp);

			await expect.element(addToolsDialog()).toBeVisible();
			await expect.element(page.getByRole('button', { name: /As-is/ })).toBeVisible();
			await expect.element(page.getByRole('button', { name: /Managed/ })).toBeVisible();
		});

		it('leaves an existing vMCP alone when nothing was queued', async () => {
			const vmcp = createIssueTrackerVMcp();
			await renderDesigner([componentEntry], vmcp);

			await expect.element(addToolsDialog()).not.toBeInTheDocument();
		});

		it('opens tool selection on the page the new vMCP navigated to', async () => {
			const entry = configurableGithub();
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [createVMCPComponent(entry)]
				},
				[entry]
			);
			queueToolSetupForCreatedVMcp(vmcp.id);

			await renderDesigner([entry], vmcp);

			await expect.element(addToolsDialog()).toBeVisible();
			await expect.element(page.getByRole('button', { name: /As-is/ })).toBeVisible();
			await expect.element(page.getByRole('button', { name: /Managed/ })).toBeVisible();
			await expect
				.element(page.getByRole('heading', { name: 'Configure GitHub', exact: true }))
				.not.toBeInTheDocument();
		});

		it('opens tool selection after creation when required policies are already fixed', async () => {
			const entry = configurableGithub();
			const vmcp = createVMCP(
				{
					components: [catalogEntryToVMCPComponent(entry)]
				},
				[entry]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			queueToolSetupForCreatedVMcp(vmcp.id);

			await renderDesigner([entry], vmcp);

			await expect.element(addToolsDialog()).toBeVisible();
			await expect
				.element(page.getByRole('heading', { name: 'Configure GitHub', exact: true }))
				.not.toBeInTheDocument();
			expect(update).not.toHaveBeenCalled();
		});

		it('offers tool selection after creation when no policy is user-supplied', async () => {
			const entry = configurableGithub();
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(entry, {
							configuration: [{ key: 'API_TOKEN', policy: 'fixed', value: 'secret' }]
						})
					]
				},
				[entry]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			queueToolSetupForCreatedVMcp(vmcp.id);

			await renderDesigner([entry], vmcp);

			await expect.element(addToolsDialog()).toBeVisible();
			await expect
				.element(page.getByRole('heading', { name: 'Configure GitHub', exact: true }))
				.not.toBeInTheDocument();
			expect(update).not.toHaveBeenCalled();
		});

		it('offers tool selection after creation when a policy is user-supplied', async () => {
			const entry = configurableGithub();
			const vmcp = createVMCP(
				{
					id: 'vmcp-1',
					displayName: 'Issue Tracker vMCP',
					components: [
						createVMCPComponent(entry, {
							configuration: [{ key: 'API_TOKEN', policy: 'userAllowed' }]
						})
					]
				},
				[entry]
			);
			const update = vi.fn();
			mockUpdateVMcp(vmcp, update);
			queueToolSetupForCreatedVMcp(vmcp.id);

			await renderDesigner([entry], vmcp);

			await expect.element(addToolsDialog()).toBeVisible();
			await expect
				.element(page.getByRole('heading', { name: 'Configure GitHub', exact: true }))
				.not.toBeInTheDocument();
			expect(update).not.toHaveBeenCalled();
			await page.getByRole('button', { name: /Managed/ }).click();
			await expect.element(page.getByLabelText('API token', { exact: false })).toBeVisible();
		});
	});
});
