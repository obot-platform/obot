import { Group } from '$lib/services';
import type { AdminAuditEvent } from '$lib/services/agent-identities/types';
import { createMockProfile, preparePageData } from '../../../tests/helpers/pageData';
import { worker } from '../../../tests/mocks/worker';
import AgentHistory from './AgentHistory.svelte';
import { http, HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

function event(overrides: Partial<AdminAuditEvent> & Pick<AdminAuditEvent, 'id'>): AdminAuditEvent {
	return {
		createdAt: `2026-01-0${overrides.id}T00:00:00Z`,
		actor: { actorType: 'user', id: '1', displayName: 'Ada Admin' },
		action: 'agent.create',
		resourceKind: 'agent',
		resourceID: '7',
		...overrides
	};
}

const agentActor = { actorType: 'agent', id: '7', displayName: 'Build Bot' };

// The events the audit returns for the agent's own events ("agent") and for what it holds, asked for
// by parent ("held"); total defaults to the count.
type Response = { items: AdminAuditEvent[]; total?: number };
let responses: Partial<Record<'agent' | 'held', Response>>;
let queries: URLSearchParams[];

beforeEach(async () => {
	queries = [];
	responses = {};
	worker.use(
		http.get('/api/admin-audit-events', ({ request }) => {
			const params = new URL(request.url).searchParams;
			queries.push(params);
			const response = responses[params.has('parentId') ? 'held' : 'agent'] ?? { items: [] };
			return HttpResponse.json({
				items: response.items,
				total: response.total ?? response.items.length,
				limit: 100,
				offset: 0
			});
		})
	);
	await preparePageData({ profile: createMockProfile([Group.ADMIN]) });
});

describe('AgentHistory', () => {
	it("shows the agent's delegation requests and delegations", async () => {
		responses = {
			agent: { items: [event({ id: 1 })] },
			held: {
				items: [
					event({
						id: 2,
						actor: agentActor,
						action: 'agent.delegation_request.create',
						resourceKind: 'agentDelegationRequest',
						resourceID: 'adr1',
						parentID: '7'
					}),
					event({
						id: 4,
						actor: agentActor,
						action: 'agent.delegation_request.redeem',
						resourceKind: 'agentDelegationRequest',
						resourceID: 'adr1',
						parentID: '7',
						details: { delegationID: 'adl1', redeemed: true }
					}),
					event({
						id: 5,
						actor: agentActor,
						action: 'agent.delegation_request.redeem',
						resourceKind: 'agentDelegationRequest',
						resourceID: 'adr2',
						parentID: '7',
						details: { delegationID: 'adl1', redeemed: false }
					}),
					event({
						id: 3,
						actor: { actorType: 'user', id: '3', displayName: 'Uma User' },
						action: 'agent.delegation.approve',
						resourceKind: 'agentDelegation',
						resourceID: 'adl1',
						parentID: '7'
					}),
					event({
						id: 6,
						action: 'agent.delegation.revoke',
						resourceKind: 'agentDelegation',
						resourceID: 'adl1',
						parentID: '7'
					})
				]
			}
		};
		render(AgentHistory, { agentId: '7' });

		await expect.element(page.getByText('Approval requested')).toBeVisible();
		await expect.element(page.getByText('Approval granted')).toBeVisible();
		await expect.element(page.getByText('Approval code redeemed')).toBeVisible();
		await expect.element(page.getByText('Approval code refused')).toBeVisible();
		await expect.element(page.getByText('Approval revoked')).toBeVisible();
		await expect.element(page.getByText(/^Build Bot ·/).first()).toBeVisible();
		await expect.element(page.getByText(/^Uma User ·/)).toBeVisible();
		await expect.element(page.getByText(/Showing the newest/)).not.toBeInTheDocument();

		// What the agent holds, its keys, delegations and requests, is asked for by the agent as its parent.
		const held = queries.find((q) => q.has('parentId'));
		expect(held?.get('parentId')).toBe('7');
		expect(held?.get('resourceKind')).toBe('apiKey,agentDelegation,agentDelegationRequest');
	});

	it('says how many changes are left out', async () => {
		responses = {
			agent: { items: [event({ id: 1 })], total: 3 },
			held: {
				items: [
					event({
						id: 2,
						action: 'agent.key.create',
						resourceKind: 'apiKey',
						resourceID: '11',
						parentID: '7'
					})
				]
			}
		};
		render(AgentHistory, { agentId: '7' });

		await expect.element(page.getByText('API key created')).toBeVisible();
		await expect.element(page.getByText('Showing the newest 2 of 4 changes.')).toBeVisible();
	});

	it('shows only the events newer than where a list that has more stops, so none is missing between them', async () => {
		// The held list has more events than it returned: its oldest returned event is the newest point
		// below which some of its events are missing. The agent's older update could sit among them, so
		// it is not shown.
		const key = { resourceKind: 'apiKey', resourceID: '11', parentID: '7' };
		responses = {
			agent: {
				items: [
					event({ id: 1, createdAt: '2026-03-01T00:00:00Z', action: 'agent.disable' }),
					event({ id: 2, createdAt: '2026-01-01T00:00:00Z', action: 'agent.update' })
				]
			},
			held: {
				items: [
					event({ id: 3, createdAt: '2026-03-02T00:00:00Z', action: 'agent.key.revoke', ...key }),
					event({ id: 4, createdAt: '2026-02-01T00:00:00Z', action: 'agent.key.create', ...key })
				],
				total: 5
			}
		};
		render(AgentHistory, { agentId: '7' });

		await expect.element(page.getByText('Agent disabled')).toBeVisible();
		await expect.element(page.getByText('API key revoked')).toBeVisible();
		await expect.element(page.getByText('API key created')).toBeVisible();
		await expect.element(page.getByText('Agent updated')).not.toBeInTheDocument();
		await expect.element(page.getByText('Showing the newest 3 of 7 changes.')).toBeVisible();
	});
});
