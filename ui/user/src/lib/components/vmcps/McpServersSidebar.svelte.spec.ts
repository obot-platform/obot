import type { EntryDrag } from '$lib/runes/vmcps/entryDrag.svelte';
import { Group } from '$lib/services';
import { mcpServersAndEntries } from '$lib/stores';
import { createMCPCatalogEntry } from '../../../tests/helpers/mcp';
import { createMockProfile, preparePageData } from '../../../tests/helpers/pageData';
import McpServersSidebar from './McpServersSidebar.svelte';
import { tick } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const github = createMCPCatalogEntry({ id: 'entry-github', name: 'GitHub' });
const slack = createMCPCatalogEntry({ id: 'entry-slack', name: 'Slack' });

function createDragStub(overrides: Partial<EntryDrag> = {}) {
	return {
		active: false,
		started: false,
		entry: undefined,
		x: 0,
		y: 0,
		wire: undefined,
		isLinked: () => false,
		isComponentLinked: () => false,
		isDragging: () => false,
		isDraggingNewEntry: false,
		disabled: false,
		activate: vi.fn(),
		cancel: vi.fn(),
		pointerDown: vi.fn(),
		pointerMove: vi.fn(),
		pointerUp: vi.fn(),
		createTarget: () => undefined,
		vmcpTarget: () => undefined,
		componentTarget: () => undefined,
		...overrides
	} as unknown as EntryDrag;
}

async function renderSidebar(
	props: Partial<{
		drag: EntryDrag;
		entries: ReturnType<typeof createMCPCatalogEntry>[];
		canCreateEntry: boolean;
		query: string;
		onSearch: (value: string) => void;
		groups: string[];
	}> = {}
) {
	const { entries = [github, slack], drag = createDragStub(), groups, ...rest } = props;
	mcpServersAndEntries.current = {
		entries,
		servers: [],
		userInstances: [],
		userConfiguredServers: [],
		loading: false,
		lastFetched: null,
		isInitialized: true
	};
	await preparePageData(groups ? { profile: createMockProfile(groups) } : undefined);
	const result = render(McpServersSidebar, {
		drag,
		onSearch: rest.onSearch ?? vi.fn(),
		...rest
	});
	return { result, drag };
}

async function clickNative(locator: ReturnType<typeof page.getByCSS>) {
	await expect.element(locator).toBeInTheDocument();
	// Native DOM click: Playwright actionability fails on the popover's click-catch overlay.
	const el = await locator.element();
	if (!(el instanceof HTMLElement)) {
		throw new Error('Expected an HTMLElement');
	}
	el.click();
	await tick();
}

function card(name: string) {
	return page.getByRole('button', { name: new RegExp(`View ${name} details`) });
}

function createEntryButton() {
	return page.getByCSS('#mcp-create-catalog-entry-button');
}

describe('McpServersSidebar.svelte', () => {
	it('filters the list by the query it is given', async () => {
		await renderSidebar({ query: 'slack' });

		await expect.element(card('Slack')).toBeVisible();
		await expect.element(card('GitHub')).not.toBeInTheDocument();
	});

	it('reports searches back to the page rather than filtering on its own', async () => {
		const onSearch = vi.fn();
		await renderSidebar({ onSearch });

		await page.getByPlaceholder('Search MCP servers...').fill('git');

		await vi.waitFor(() => expect(onSearch).toHaveBeenCalledWith('git'));
	});

	it.each([
		['power users', [Group.POWERUSER]],
		['admins', [Group.ADMIN]]
	])('shows create entry button for %s when the catalog is empty', async (_label, groups) => {
		await renderSidebar({ entries: [], groups, canCreateEntry: true });

		await expect.element(createEntryButton()).toBeVisible();
		await expect.element(page.getByRole('status')).not.toBeInTheDocument();
	});

	it.each([
		['regular users', [Group.USER]],
		['readonly admins', [Group.AUDITOR]]
	])('says so when nothing is left to show for %s', async (_label, groups) => {
		await renderSidebar({ entries: [], groups, canCreateEntry: false });

		await expect.element(page.getByRole('status')).toBeVisible();
		await expect.element(createEntryButton()).not.toBeInTheDocument();
	});

	it.each([
		['readonly admins', [Group.ADMIN_READONLY]],
		['auditors', [Group.AUDITOR]]
	])('only lists entries %s can connect to', async (_label, groups) => {
		const accessible = createMCPCatalogEntry({
			id: 'entry-accessible',
			name: 'Accessible',
			canConnect: true
		});
		const inaccessible = createMCPCatalogEntry({
			id: 'entry-inaccessible',
			name: 'Inaccessible',
			canConnect: false
		});
		await renderSidebar({ entries: [accessible, inaccessible], groups });

		await expect.element(card('Accessible')).toBeVisible();
		await expect.element(card('Inaccessible')).not.toBeInTheDocument();
	});

	it('says nothing is available when a readonly admin cannot connect to any entry', async () => {
		const inaccessible = createMCPCatalogEntry({
			id: 'entry-inaccessible',
			name: 'Inaccessible',
			canConnect: false
		});
		await renderSidebar({
			entries: [inaccessible],
			groups: [Group.AUDITOR],
			canCreateEntry: false
		});

		await expect.element(page.getByRole('status')).toBeVisible();
		await expect.element(createEntryButton()).not.toBeInTheDocument();
		await expect.element(card('Inaccessible')).not.toBeInTheDocument();
	});

	it('reorders the list by name and created date', async () => {
		const bravo = createMCPCatalogEntry({
			id: 'entry-bravo',
			name: 'Bravo',
			created: '2020-01-01T00:00:00.000Z'
		});
		const zulu = createMCPCatalogEntry({
			id: 'entry-zulu',
			name: 'Zulu',
			created: '2024-06-01T00:00:00.000Z'
		});
		await renderSidebar({ entries: [zulu, bravo] });

		async function cardOrder() {
			const els = await page.getByRole('button', { name: /View .+ details/ }).elements();
			return els.map((el) => el.getAttribute('aria-label'));
		}

		await vi.waitFor(async () => {
			expect(await cardOrder()).toEqual([
				'View Bravo details, or drag it onto a vMCP or Create vMCP',
				'View Zulu details, or drag it onto a vMCP or Create vMCP'
			]);
		});

		await page.getByRole('combobox', { name: 'Sort by' }).click();
		await page.getByRole('button', { name: 'Created Date', exact: true }).click();
		await tick();

		await vi.waitFor(async () => {
			expect(await cardOrder()).toEqual([
				'View Zulu details, or drag it onto a vMCP or Create vMCP',
				'View Bravo details, or drag it onto a vMCP or Create vMCP'
			]);
		});
	});

	describe('create entry button', () => {
		it('appears only for users allowed to create entries', async () => {
			await renderSidebar({ canCreateEntry: false });
			await expect.element(createEntryButton()).not.toBeInTheDocument();

			await renderSidebar({ canCreateEntry: true });
			await expect.element(createEntryButton()).toBeVisible();
		});
	});

	describe('drag sources', () => {
		it('hands a press on a server card to the drag state', async () => {
			const { drag } = await renderSidebar();

			const el = await card('GitHub').element();
			el.dispatchEvent(
				new PointerEvent('pointerdown', { bubbles: true, cancelable: true, pointerId: 3 })
			);

			expect(drag.pointerDown).toHaveBeenCalled();
			expect(vi.mocked(drag.pointerDown).mock.calls[0][1]).toMatchObject({ id: github.id });
		});

		it('treats Enter on a server card as a plain activation', async () => {
			const { drag } = await renderSidebar();

			const el = await card('GitHub').element();
			el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));

			expect(drag.activate).toHaveBeenCalled();
			expect(vi.mocked(drag.activate).mock.calls[0][0]).toMatchObject({ id: github.id });
		});

		it('activates without an entry from the create card, which has none yet', async () => {
			const { drag } = await renderSidebar({ canCreateEntry: true });

			const el = await createEntryButton().element();
			el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));

			expect(drag.activate).toHaveBeenCalledWith();
		});

		it('dims the card that is being dragged', async () => {
			await renderSidebar({
				drag: createDragStub({ active: true, isDragging: (entry) => entry.id === github.id })
			});

			await expect.element(card('GitHub')).toHaveClass(/opacity-30/);
			await expect.element(card('Slack')).not.toHaveClass(/opacity-30/);
		});
	});

	describe('server settings popover', () => {
		const deprecated = createMCPCatalogEntry({
			id: 'entry-old',
			name: 'Old Server',
			manifest: { metadata: { deprecated: 'true' } }
		});

		it('hides deprecated servers until they are switched on', async () => {
			await renderSidebar({ entries: [github, deprecated] });

			await expect.element(card('Old Server')).not.toBeInTheDocument();

			await clickNative(page.getByCSS('#mcp-server-settings-button'));
			await clickNative(page.getByCSS('input[type="checkbox"].checkbox'));

			await expect.element(card('Old Server')).toBeVisible();
		});

		it('keeps servers that match any selected category', async () => {
			const githubDev = createMCPCatalogEntry({
				id: 'entry-github',
				name: 'GitHub',
				manifest: { metadata: { categories: 'devtools' } }
			});
			const slackChat = createMCPCatalogEntry({
				id: 'entry-slack',
				name: 'Slack',
				manifest: { metadata: { categories: 'communication' } }
			});
			const plain = createMCPCatalogEntry({ id: 'entry-plain', name: 'Plain' });
			await renderSidebar({ entries: [githubDev, slackChat, plain] });

			await clickNative(page.getByCSS('#mcp-server-settings-button'));
			await page.getByRole('combobox', { name: 'Filter By', exact: false }).click();
			await page.getByRole('button', { name: 'devtools', exact: true }).click();
			await tick();

			await expect.element(card('GitHub')).toBeVisible();
			await expect.element(card('Slack')).not.toBeInTheDocument();
			await expect.element(card('Plain')).not.toBeInTheDocument();

			await page.getByRole('combobox', { name: 'Filter By', exact: false }).click();
			await page.getByRole('button', { name: 'communication', exact: true }).click();
			await tick();

			await expect.element(card('GitHub')).toBeVisible();
			await expect.element(card('Slack')).toBeVisible();
			await expect.element(card('Plain')).not.toBeInTheDocument();

			await expect.element(page.getByRole('button', { name: 'Remove devtools' })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Remove communication' }))
				.toBeVisible();

			await page.getByRole('button', { name: 'Remove communication' }).click();
			await tick();

			await expect.element(card('GitHub')).toBeVisible();
			await expect.element(card('Slack')).not.toBeInTheDocument();
			await expect.element(card('Plain')).not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Remove communication' }))
				.not.toBeInTheDocument();
		});
	});
});
