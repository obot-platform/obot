import { page as appPage } from '$app/state';
import type { AuditLogExport } from '$lib/services';
import { preparePageData } from '../../../../tests/helpers/pageData';
import { createAgent } from '../../../../tests/mocks/agentIdentities';
import { worker } from '../../../../tests/mocks/worker';
import CreateAuditLogExportForm from './CreateAuditLogExportForm.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

afterEach(() => {
	(appPage.url as URL).searchParams.delete('mcp_server');
	(appPage.url as URL).searchParams.delete('user_id');
	(appPage.url as URL).searchParams.delete('event_type');
	(appPage.url as URL).searchParams.delete('actor_kind');
});

test('preserves comma-containing server names when creating and viewing exports', async () => {
	const name = 'Outlook, Calendar';
	(appPage.url as URL).searchParams.set('mcp_server', JSON.stringify([name]));
	const onSubmit = vi.fn();
	worker.use(
		http.get('/api/mcp-audit-logs/filter-options/:filter', () =>
			HttpResponse.json({ options: [name] })
		),
		http.post('/api/audit-log-exports', async ({ request }) =>
			HttpResponse.json(await request.json())
		)
	);
	await preparePageData();
	const view = await render(CreateAuditLogExportForm, { onCancel: vi.fn(), onSubmit });
	await expect.element(page.getByCSS('#mcp_server')).toHaveTextContent(name);
	await page.getByLabelText('Export Name').fill('Comma names');
	await page.getByLabelText('Bucket Name').fill('audit-logs');
	await vi.waitFor(() =>
		expect(page.getByRole('button', { name: 'Create Export', exact: true })).toBeEnabled()
	);
	// A forced pointer click lands wherever the button was, so a layout shift or overlay can
	// swallow it; clicking the element itself always submits the form.
	(
		page.getByRole('button', { name: 'Create Export', exact: true }).element() as HTMLElement
	).click();
	await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
	const exported = onSubmit.mock.calls[0][0] as AuditLogExport;
	expect(exported.filters?.mcpServers).toEqual([name]);
	await view.unmount();
	await render(CreateAuditLogExportForm, {
		onCancel: vi.fn(),
		onSubmit: vi.fn(),
		mode: 'view',
		initialData: exported
	});
	await expect.element(page.getByCSS('#mcp_server')).toHaveTextContent(name);
});

// Picks options in the multi-select labelled `name`. Picking one closes the dropdown.
async function pickOptions(name: string, options: string[]) {
	for (const option of options) {
		await page.getByRole('combobox', { name, exact: true }).click();
		await page.getByRole('button', { name: option, exact: true }).last().click();
	}
}

test('offers the admin change type with only its own filters, and sends them', async () => {
	const filterOptions = vi.fn();
	const onSubmit = vi.fn();
	let body: Record<string, unknown> | undefined;
	worker.use(
		http.get('/api/mcp-audit-logs/filter-options/:filter', () => {
			filterOptions();
			return HttpResponse.json({ options: [] });
		}),
		http.get('/api/llm-audit-logs/filter-options/:filter', () => {
			filterOptions();
			return HttpResponse.json({ options: [] });
		}),
		http.post('/api/audit-log-exports', async ({ request }) => {
			body = (await request.json()) as Record<string, unknown>;
			return HttpResponse.json({ ...body, id: 'export-1' });
		})
	);
	await preparePageData();
	const view = await render(CreateAuditLogExportForm, {
		onCancel: vi.fn(),
		onSubmit,
		logType: 'admin'
	});

	await expect
		.element(page.getByLabelText('Key Prefix (Optional)'))
		.toHaveAttribute('placeholder', expect.stringContaining('admin-audit-events'));
	await expect.element(page.getByText('Log Sources')).not.toBeInTheDocument();
	await page.getByRole('button', { name: 'Advanced Options' }).click();
	await expect.element(page.getByRole('combobox', { name: 'Resource Kinds' })).toBeVisible();
	await expect.element(page.getByRole('combobox', { name: 'Actions', exact: true })).toBeVisible();
	await expect.element(page.getByRole('combobox', { name: 'Actors', exact: true })).toBeVisible();
	await expect.element(page.getByLabelText('Resource IDs')).toBeVisible();
	await expect.element(page.getByLabelText('Search Query')).not.toBeInTheDocument();
	await expect.element(page.getByText('Model Providers')).not.toBeInTheDocument();
	await expect.element(page.getByText('MCP Servers')).not.toBeInTheDocument();
	expect(filterOptions).not.toHaveBeenCalled();

	await page.getByLabelText('Export Name').fill('Agent changes');
	await page.getByLabelText('Bucket Name').fill('audit-logs');
	await pickOptions('Resource Kinds', ['Agent', 'API Key']);
	await pickOptions('Actions', ['agent.key.revoke']);
	await pickOptions('Actors', ['System']);
	await page.getByLabelText('Resource IDs').fill('7, 12');
	// Clicking the element itself always submits the form; see the test above.
	(
		page.getByRole('button', { name: 'Create Export', exact: true }).element() as HTMLElement
	).click();

	await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
	expect(body).toMatchObject({
		name: 'Agent changes',
		type: 'admin',
		bucket: 'audit-logs',
		adminFilters: {
			// The order is the order picked in, which means nothing to the filter.
			resourceKinds: expect.arrayContaining(['agent', 'apiKey']),
			resourceIDs: ['7', '12'],
			actors: ['system'],
			actions: ['agent.key.revoke']
		}
	});
	expect((body?.adminFilters as { resourceKinds: string[] }).resourceKinds).toHaveLength(2);
	expect(body).not.toHaveProperty('filters');
	expect(body).not.toHaveProperty('llmFilters');

	await view.unmount();
	await render(CreateAuditLogExportForm, {
		onCancel: vi.fn(),
		onSubmit: vi.fn(),
		mode: 'view',
		logType: 'admin',
		initialData: onSubmit.mock.calls[0][0] as AuditLogExport
	});
	await expect.element(page.getByCSS('#admin_action')).toHaveTextContent('agent.key.revoke');
	await expect.element(page.getByLabelText('Resource IDs')).toHaveValue('7,12');
});

// The approval protocol of agents acting on behalf of users is recorded with the agent as the actor
// of its requests, so an export can select it by agent, kind and action.
test('filters admin changes by the delegation events and the agents that made them', async () => {
	const onSubmit = vi.fn();
	let body: Record<string, unknown> | undefined;
	worker.use(
		http.get('/api/agents', () =>
			HttpResponse.json({ items: [createAgent({ id: '7', displayName: 'Build Bot' })] })
		),
		http.post('/api/audit-log-exports', async ({ request }) => {
			body = (await request.json()) as Record<string, unknown>;
			return HttpResponse.json({ ...body, id: 'export-1' });
		})
	);
	await preparePageData();
	await render(CreateAuditLogExportForm, { onCancel: vi.fn(), onSubmit, logType: 'admin' });

	await page.getByRole('button', { name: 'Advanced Options' }).click();
	await page.getByLabelText('Export Name').fill('Delegations');
	await page.getByLabelText('Bucket Name').fill('audit-logs');
	await pickOptions('Resource Kinds', ['Agent Delegation Request']);
	await pickOptions('Actions', ['agent.delegation_request.redeem']);
	await pickOptions('Actors', ['Build Bot (agent)']);
	// Clicking the element itself always submits the form; see the first test.
	(
		page.getByRole('button', { name: 'Create Export', exact: true }).element() as HTMLElement
	).click();

	await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
	expect(body).toMatchObject({
		adminFilters: {
			resourceKinds: ['agentDelegationRequest'],
			actors: ['agent:7'],
			actions: ['agent.delegation_request.redeem']
		}
	});
});

afterEach(() => {
	for (const key of ['actor', 'user_id', 'on_behalf_of', 'include_on_behalf_of']) {
		(appPage.url as URL).searchParams.delete(key);
	}
});

// Submits a form filled in with a name and a bucket, and returns what was sent.
async function submitExport(logType: 'mcp' | 'llm') {
	let body: Record<string, unknown> | undefined;
	worker.use(
		http.get('/api/mcp-audit-logs/filter-options/:filter', () =>
			HttpResponse.json({ options: [] })
		),
		http.get('/api/llm-audit-logs/filter-options/:filter', () =>
			HttpResponse.json({ options: [] })
		),
		http.post('/api/audit-log-exports', async ({ request }) => {
			body = (await request.json()) as Record<string, unknown>;
			return HttpResponse.json({ ...body, id: 'export-1' });
		})
	);
	await preparePageData();
	const onSubmit = vi.fn();
	await render(CreateAuditLogExportForm, { onCancel: vi.fn(), onSubmit, logType });
	await page.getByLabelText('Export Name').fill('For a user');
	await page.getByLabelText('Bucket Name').fill('audit-logs');
	// Clicking the element itself always submits the form; see the first test.
	(
		page.getByRole('button', { name: 'Create Export', exact: true }).element() as HTMLElement
	).click();
	await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
	return body;
}

test('carries the on-behalf-of filter from the MCP audit logs into the export', async () => {
	(appPage.url as URL).searchParams.set('actor', 'agent:7');
	(appPage.url as URL).searchParams.set('on_behalf_of', '3,4');

	const body = await submitExport('mcp');

	expect(body?.filters).toMatchObject({ actors: ['agent:7'], onBehalfOf: ['3', '4'] });
});

test('carries the on-behalf-of filter from the LLM audit logs into the export', async () => {
	(appPage.url as URL).searchParams.set('user_id', 'agent:7');
	(appPage.url as URL).searchParams.set('on_behalf_of', '3');

	const body = await submitExport('llm');

	expect(body?.llmFilters).toMatchObject({ userIDs: ['agent:7'], onBehalfOf: ['3'] });
});

test('carries the include on-behalf-of choice from the MCP audit logs into the export', async () => {
	(appPage.url as URL).searchParams.set('actor', '3');
	(appPage.url as URL).searchParams.set('include_on_behalf_of', 'true');

	const body = await submitExport('mcp');

	expect(body?.filters).toMatchObject({ actors: ['3'], includeOnBehalfOf: true });
	await expect
		.element(page.getByRole('checkbox', { name: 'Include actions on behalf of these users' }))
		.toBeChecked();
});

test('carries the include on-behalf-of choice from the LLM audit logs into the export', async () => {
	(appPage.url as URL).searchParams.set('user_id', '3');
	(appPage.url as URL).searchParams.set('include_on_behalf_of', 'true');

	const body = await submitExport('llm');

	expect(body?.llmFilters).toMatchObject({ userIDs: ['3'], includeOnBehalfOf: true });
});

test('shows the include on-behalf-of choice of an export it views', async () => {
	await preparePageData();
	await render(CreateAuditLogExportForm, {
		onCancel: vi.fn(),
		onSubmit: vi.fn(),
		mode: 'view',
		initialData: {
			id: 'export-1',
			name: 'For a user',
			bucket: 'audit-logs',
			filters: { actors: ['3'], includeOnBehalfOf: true }
		} as AuditLogExport
	});

	await expect
		.element(page.getByRole('checkbox', { name: 'Include actions on behalf of these users' }))
		.toBeChecked();
});

test('names the agents among the users it filters by', async () => {
	// An agent's calls carry no user ID: the users filter lists it as "agent:<id>". The filter is
	// offered only for MCP calls alone.
	(appPage.url as URL).searchParams.set('user_id', 'agent:7');
	(appPage.url as URL).searchParams.set('event_type', 'mcp_call');
	worker.use(
		http.get('/api/mcp-audit-logs/filter-options/:filter', ({ params }) =>
			HttpResponse.json({ options: params.filter === 'user_id' ? ['agent:7'] : [] })
		)
	);
	worker.use(http.get('/api/agents', () => HttpResponse.json({ items: [createAgent()] })));
	await preparePageData();
	await render(CreateAuditLogExportForm, { onCancel: vi.fn(), onSubmit: vi.fn() });
	await expect.element(page.getByCSS('#user_id')).toHaveTextContent('Build Bot');
	await expect.element(page.getByCSS('#user_id')).not.toHaveTextContent('agent:7');
});

test('carries the actor kind filter over from the audit logs and sends it', async () => {
	// The filter is offered only for MCP calls alone.
	(appPage.url as URL).searchParams.set('actor_kind', 'agent');
	(appPage.url as URL).searchParams.set('event_type', 'mcp_call');
	const onSubmit = vi.fn();
	worker.use(
		http.get('/api/mcp-audit-logs/filter-options/:filter', ({ params }) =>
			HttpResponse.json({ options: params.filter === 'actor_kind' ? ['user', 'agent'] : [] })
		),
		http.post('/api/audit-log-exports', async ({ request }) =>
			HttpResponse.json({ ...((await request.json()) as object), id: 'export-1' })
		)
	);
	await preparePageData();
	await render(CreateAuditLogExportForm, { onCancel: vi.fn(), onSubmit });
	await expect.element(page.getByCSS('#actor_kind')).toHaveTextContent('Agent');
	await page.getByLabelText('Export Name').fill('Agent calls');
	await page.getByLabelText('Bucket Name').fill('audit-logs');
	// Clicking the element itself always submits the form; see the first test.
	(
		page.getByRole('button', { name: 'Create Export', exact: true }).element() as HTMLElement
	).click();
	await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
	expect(onSubmit.mock.calls[0][0].filters.actorKinds).toEqual(['agent']);
});
