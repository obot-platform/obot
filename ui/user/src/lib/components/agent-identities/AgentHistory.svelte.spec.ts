import type { AdminAuditEvent } from '$lib/services/agent-identities/types';
import { worker } from '../../../tests/mocks/worker';
import AgentHistory from './AgentHistory.svelte';
import { http, HttpResponse } from 'msw';
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

function event(id: number, createdAt: string, action: string): AdminAuditEvent {
	return {
		id,
		createdAt,
		actor: { actorType: 'user', id: '1', displayName: 'Ada Admin' },
		action,
		resourceKind: action.startsWith('agent.key') ? 'apiKey' : 'agent',
		resourceID: String(id)
	} as AdminAuditEvent;
}

// Serves the agent's own events and its keys' events, each list with its total.
function mockHistory(
	agent: { items: AdminAuditEvent[]; total: number },
	keys: { items: AdminAuditEvent[]; total: number }
) {
	worker.use(
		http.get('/api/admin-audit-events', ({ request }) => {
			const list =
				new URL(request.url).searchParams.get('resourceKind') === 'apiKey' ? keys : agent;
			return HttpResponse.json({ ...list, limit: 100, offset: 0 });
		})
	);
}

describe('AgentHistory', () => {
	it('shows only the events newer than where a list that has more stops, so none is missing between them', async () => {
		// The keys' list has more events than it returned: its oldest returned event is the newest
		// point below which some of its events are missing. The agent's older update could sit among
		// them, so it is not shown.
		mockHistory(
			{
				items: [
					event(1, '2026-03-01T00:00:00Z', 'agent.disable'),
					event(2, '2026-01-01T00:00:00Z', 'agent.update')
				],
				total: 2
			},
			{
				items: [
					event(3, '2026-03-02T00:00:00Z', 'agent.key.revoke'),
					event(4, '2026-02-01T00:00:00Z', 'agent.key.create')
				],
				total: 5
			}
		);
		await render(AgentHistory, { agentId: '7' });

		await expect.element(page.getByText('Agent disabled')).toBeVisible();
		await expect.element(page.getByText('API key revoked')).toBeVisible();
		await expect.element(page.getByText('API key created')).toBeVisible();
		await expect.element(page.getByText('Agent updated')).not.toBeInTheDocument();
		await expect.element(page.getByText('Showing the newest 3 of 7 changes.')).toBeVisible();
	});

	it('shows every event when no list has more', async () => {
		mockHistory(
			{ items: [event(1, '2026-01-01T00:00:00Z', 'agent.update')], total: 1 },
			{ items: [event(2, '2026-03-02T00:00:00Z', 'agent.key.create')], total: 1 }
		);
		await render(AgentHistory, { agentId: '7' });

		await expect.element(page.getByText('Agent updated')).toBeVisible();
		await expect.element(page.getByText('API key created')).toBeVisible();
		await expect.element(page.getByText(/Showing the newest/)).not.toBeInTheDocument();
	});
});
