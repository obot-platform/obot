import type { AuditLogDetails, AuditLogEvent } from '$lib/services';
import AuditLogEventDetails from './AuditLogEventDetails.svelte';
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

function auditLog(details: Partial<AuditLogDetails>): AuditLogEvent & { user: string } {
	return {
		id: 7,
		user: 'user-1',
		timestamp: {
			occurredAt: '2026-11-12T18:54:06Z',
			recordedAt: '2026-11-12T18:54:06Z',
			source: 'server'
		},
		eventType: 'mcp_call',
		actor: { actorType: 'user', id: 'user-1' },
		action: { operation: 'tools/list' },
		target: { targetType: 'mcp_server', name: 'GitHub' },
		outcome: { status: 'success', httpStatus: 200 },
		details: {
			payloadRedacted: false,
			request: { body: { jsonrpc: '2.0', id: 2, method: 'tools/list' }, mutated: false },
			...details
		}
	};
}

describe('AuditLogEventDetails unavailable payloads', () => {
	it('names the payloads that could not be loaded', async () => {
		render(AuditLogEventDetails, {
			auditLog: auditLog({ unavailablePayloads: ['response.body', 'rawEvent'] }),
			onClose: () => {}
		});

		await expect
			.element(
				page.getByText('Some payloads for this event could not be loaded: response.body, rawEvent.')
			)
			.toBeVisible();
		// The bodies that were read are still shown.
		await expect.element(page.getByText('Request / Tool Input')).toBeVisible();
	});

	it('shows no notice when every payload was loaded', async () => {
		render(AuditLogEventDetails, {
			auditLog: auditLog({
				response: { body: { jsonrpc: '2.0', id: 2, result: { tools: [] } }, mutated: false }
			}),
			onClose: () => {}
		});

		await expect.element(page.getByText('Response / Tool Output')).toBeVisible();
		await expect.element(page.getByText(/could not be loaded/)).not.toBeInTheDocument();
	});
});

describe('AuditLogEventDetails filters', () => {
	const webhookStatuses = [
		{
			type: 'authorization',
			name: 'Keycloak policy',
			filterID: 'mwv1keycloak',
			status: 'deny',
			durationMs: 12,
			message: 'Your account does not have permission for tools/call:get-env on this server.',
			reasonAdmin: 'Keycloak realm denied scope "tools/call:get-env".',
			request: { subject: { type: 'user', id: '1' } }
		},
		{
			type: 'request',
			name: 'PII redaction',
			tool: 'guardrail',
			status: 'mutated',
			message: 'redacted by guardrail filter PII redaction'
		}
	];

	it('summarizes each filter above the raw statuses', async () => {
		render(AuditLogEventDetails, {
			auditLog: auditLog({ webhookStatuses }),
			onClose: () => {}
		});

		const filters = page.getByRole('region', { name: 'Filters' });
		await expect.element(filters.getByText('Keycloak policy')).toBeVisible();
		await expect.element(filters.getByText('Denied')).toBeVisible();
		await expect.element(filters.getByText('Authorization')).toBeVisible();
		await expect.element(filters.getByText('12 ms')).toBeVisible();
		await expect
			.element(filters.getByText(/Admin reason: Keycloak realm denied scope/))
			.toBeVisible();
		await expect.element(filters.getByText(/Filter ID: mwv1keycloak/)).toBeVisible();
		await expect.element(filters.getByText('PII redaction')).toBeVisible();
		await expect.element(filters.getByText('Modified')).toBeVisible();
		// The raw statuses, with the authorization request, are still shown.
		await expect.element(page.getByText('Filter Statuses')).toBeVisible();
	});

	it('shows filter outcomes when payloads are hidden', async () => {
		render(AuditLogEventDetails, {
			auditLog: auditLog({ payloadRedacted: true, request: undefined, webhookStatuses }),
			onClose: () => {}
		});

		await expect
			.element(page.getByRole('region', { name: 'Filters' }).getByText('Keycloak policy'))
			.toBeVisible();
	});

	it('names an older authorization entry by its filter ID', async () => {
		render(AuditLogEventDetails, {
			auditLog: auditLog({
				webhookStatuses: [
					{ type: 'authorization', filterID: 'mwv1old', status: 'allow', message: '' }
				]
			}),
			onClose: () => {}
		});

		const filters = page.getByRole('region', { name: 'Filters' });
		await expect.element(filters.getByText('mwv1old')).toBeVisible();
		await expect.element(filters.getByText('Allowed')).toBeVisible();
		await expect.element(filters.getByText('Filter ID:')).not.toBeInTheDocument();
	});

	it('has no filters section when no filter ran', async () => {
		render(AuditLogEventDetails, { auditLog: auditLog({}), onClose: () => {} });

		await expect
			.element(
				page
					.getByRole('heading', { name: 'Request / Tool Input' })
					.or(page.getByText('Request / Tool Input'))
			)
			.toBeVisible();
		await expect.element(page.getByRole('region', { name: 'Filters' })).not.toBeInTheDocument();
	});
});
