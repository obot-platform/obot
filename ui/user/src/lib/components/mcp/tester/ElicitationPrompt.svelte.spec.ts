import type { MCPTesterSession, TesterElicitation } from '$lib/services/mcp/tester.svelte';
import ElicitationPrompt from './ElicitationPrompt.svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const confirmation: TesterElicitation = {
	id: 7,
	message: 'Trash "Budget.xlsx"?',
	requestedSchema: {
		type: 'object',
		properties: { confirm: { type: 'boolean', title: 'Confirm' } },
		required: ['confirm']
	}
};

function renderPrompt(activeElicitation: TesterElicitation | undefined) {
	const respondToElicitation = vi.fn();
	const session = { activeElicitation, respondToElicitation } as unknown as MCPTesterSession;
	render(ElicitationPrompt, { session, serverName: 'Google Drive' });
	return respondToElicitation;
}

describe('ElicitationPrompt', () => {
	it('attributes the request to the upstream server', async () => {
		renderPrompt(confirmation);

		await expect
			.element(page.getByRole('region', { name: 'Input requested by Google Drive' }))
			.toBeVisible();
		await expect
			.element(page.getByText(/Google Drive is asking for this through MCP elicitation/))
			.toBeVisible();
	});

	it('shows the server message and submits the form content', async () => {
		const respond = renderPrompt(confirmation);

		await expect.element(page.getByText('Trash "Budget.xlsx"?')).toBeVisible();
		await page.getByRole('checkbox', { name: /Confirm/ }).click();
		await page.getByRole('button', { name: 'Submit' }).click();

		expect(respond).toHaveBeenCalledWith(7, { action: 'accept', content: { confirm: true } });
	});

	it('renders the message as inline Markdown', async () => {
		renderPrompt({
			...confirmation,
			message: 'You\'re about to move **"Shared Test"** to the trash.'
		});

		await expect.element(page.getByText('"Shared Test"')).toBeVisible();
		await expect.element(page.getByText(/\*\*/)).not.toBeInTheDocument();
	});

	it('shows enumNames labels and submits the matching value', async () => {
		const respond = renderPrompt({
			...confirmation,
			requestedSchema: {
				type: 'object',
				properties: {
					approval_choice: {
						type: 'string',
						title: 'Allow?',
						enum: ['ALLOW_ONCE', 'DENY_ONCE'],
						enumNames: ['Allow once', "Don't allow"]
					}
				},
				required: ['approval_choice']
			}
		});

		await page.getByRole('combobox', { name: /Allow\?/ }).selectOptions("Don't allow");
		await page.getByRole('button', { name: 'Submit' }).click();

		expect(respond).toHaveBeenCalledWith(7, {
			action: 'accept',
			content: { approval_choice: 'DENY_ONCE' }
		});
	});

	it('shows titled oneOf options and submits the matching const', async () => {
		const respond = renderPrompt({
			...confirmation,
			requestedSchema: {
				type: 'object',
				properties: {
					approval_choice: {
						type: 'string',
						title: 'Allow?',
						oneOf: [
							{ const: 'ALLOW_ONCE', title: 'Allow once' },
							{ const: 'DENY_ONCE', title: "Don't allow" }
						]
					}
				},
				required: ['approval_choice']
			}
		});

		await page.getByRole('combobox', { name: /Allow\?/ }).selectOptions("Don't allow");
		await page.getByRole('button', { name: 'Submit' }).click();

		expect(respond).toHaveBeenCalledWith(7, {
			action: 'accept',
			content: { approval_choice: 'DENY_ONCE' }
		});
	});

	it('starts a required yes/no field as no, which the user can submit', async () => {
		const respond = renderPrompt(confirmation);

		await expect.element(page.getByRole('checkbox', { name: /Confirm/ })).not.toBeChecked();
		await page.getByRole('button', { name: 'Submit' }).click();

		expect(respond).toHaveBeenCalledWith(7, { action: 'accept', content: { confirm: false } });
	});

	it('leaves a choice unset until the user picks one', async () => {
		renderPrompt({
			...confirmation,
			requestedSchema: {
				type: 'object',
				properties: {
					approval_choice: {
						type: 'string',
						title: 'Allow?',
						enum: ['ALLOW_ONCE', 'DENY_ONCE'],
						enumNames: ['Allow once', "Don't allow"]
					},
					confirm: { type: 'boolean', title: 'Confirm' }
				},
				required: ['approval_choice', 'confirm']
			}
		});

		await expect.element(page.getByRole('combobox', { name: /Allow\?/ })).toHaveValue('-1');
		await expect.element(page.getByRole('checkbox', { name: /Confirm/ })).not.toBeChecked();
		await expect.element(page.getByRole('button', { name: 'Submit' })).toBeDisabled();
	});

	it('keeps a default the server set', async () => {
		const respond = renderPrompt({
			...confirmation,
			requestedSchema: {
				type: 'object',
				properties: {
					approval_choice: {
						type: 'string',
						title: 'Allow?',
						enum: ['ALLOW_ONCE', 'DENY_ONCE'],
						default: 'DENY_ONCE'
					}
				},
				required: ['approval_choice']
			}
		});

		await page.getByRole('button', { name: 'Submit' }).click();

		expect(respond).toHaveBeenCalledWith(7, {
			action: 'accept',
			content: { approval_choice: 'DENY_ONCE' }
		});
	});

	it('renders a titled multi-select as a generated form', async () => {
		const respond = renderPrompt({
			...confirmation,
			requestedSchema: {
				type: 'object',
				properties: {
					files: {
						type: 'array',
						title: 'Files',
						items: {
							anyOf: [
								{ const: 'a', title: 'Budget' },
								{ const: 'b', title: 'Roadmap' }
							]
						}
					}
				},
				required: ['files']
			}
		});

		await page.getByRole('button', { name: 'Add item' }).click();
		await page.getByRole('combobox').selectOptions('Roadmap');
		await page.getByRole('button', { name: 'Submit' }).click();

		expect(respond).toHaveBeenCalledWith(7, { action: 'accept', content: { files: ['b'] } });
	});

	it('declines without content', async () => {
		const respond = renderPrompt(confirmation);

		await page.getByRole('button', { name: 'Decline' }).click();

		expect(respond).toHaveBeenCalledWith(7, { action: 'decline' });
	});

	it('cancels without content', async () => {
		const respond = renderPrompt(confirmation);

		await page.getByRole('button', { name: 'Cancel' }).click();

		expect(respond).toHaveBeenCalledWith(7, { action: 'cancel' });
	});

	it('renders nothing when no input is requested', async () => {
		renderPrompt(undefined);

		await expect
			.element(page.getByRole('region', { name: /Input requested/ }))
			.not.toBeInTheDocument();
	});
});
