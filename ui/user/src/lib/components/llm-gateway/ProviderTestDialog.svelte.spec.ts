import { worker } from '../../../tests/mocks/worker';
import ProviderTestDialog from './ProviderTestDialog.svelte';
import { http, HttpResponse } from 'msw';
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

function apiKey(id: number, name: string, overrides: Record<string, unknown> = {}) {
	return {
		id,
		userId: 1,
		name,
		canAccessAPI: false,
		canAccessLLMProxy: true,
		canAccessSkills: false,
		canAccessDeviceScans: false,
		createdAt: '2026-01-01T00:00:00.000Z',
		...overrides
	};
}

const DEFAULT_KEY = apiKey(2, 'default key');

const models = [
	{ id: 'm1gpt', name: 'gpt', targetModel: 'openai/gpt-5-mini', usage: 'llm', active: true },
	{ id: 'm1old', name: 'old', targetModel: 'openai/gpt-old', usage: 'llm', active: false },
	{ id: 'm1emb', name: 'emb', targetModel: 'openai/embed', usage: 'text-embedding', active: true },
	{ id: 'm1claude', name: 'claude', targetModel: 'anthropic/claude', usage: 'llm', active: true }
];

function sse(...events: unknown[]) {
	return new HttpResponse(events.map((event) => `data: ${JSON.stringify(event)}\n\n`).join(''), {
		headers: { 'Content-Type': 'text/event-stream' }
	});
}

function mockModels(apiKeys: unknown[] = [DEFAULT_KEY]) {
	worker.use(
		http.get('/api/models', () => HttpResponse.json({ items: models })),
		http.get('/api/api-keys', () => HttpResponse.json({ items: apiKeys }))
	);
}

async function openDialog(provider = 'openai') {
	const result = await render(ProviderTestDialog);
	await result.component.open(provider);
	return result;
}

const PASTED_KEY = 'ok1-1-2-pastedsecret';

function keyInput() {
	return page.getByLabelText('LLM Gateway API Key');
}

async function openWithKey(provider = 'openai') {
	const result = await openDialog(provider);
	await keyInput().fill(PASTED_KEY);
	return result;
}

describe('ProviderTestDialog', () => {
	it('offers only active LLM models of the provider', async () => {
		mockModels();
		await openDialog();

		const picker = page.getByRole('combobox', { name: 'Model' });
		await expect.element(picker).toHaveTextContent('openai/gpt-5-mini');
		await picker.click();
		await expect
			.element(page.getByRole('button', { name: 'openai/gpt-5-mini', exact: true }))
			.toBeVisible();
		await expect.element(page.getByText('openai/gpt-old')).not.toBeInTheDocument();
		await expect.element(page.getByText('openai/embed')).not.toBeInTheDocument();
		await expect.element(page.getByText('anthropic/claude')).not.toBeInTheDocument();
	});

	it('requires an API key before sending', async () => {
		mockModels();
		await openDialog();

		await expect.element(page.getByRole('button', { name: 'Send' })).toBeDisabled();
		await keyInput().fill('   ');
		await expect.element(page.getByRole('button', { name: 'Send' })).toBeDisabled();
		await keyInput().fill(PASTED_KEY);
		await expect.element(page.getByRole('button', { name: 'Send' })).toBeEnabled();
	});

	it('hides the pasted key until it is revealed', async () => {
		mockModels();
		await openDialog();

		await expect.element(keyInput()).toHaveAttribute('type', 'password');
		await expect.element(keyInput()).toHaveAttribute('autocomplete', 'off');

		await keyInput().fill(PASTED_KEY);
		await page.getByRole('button', { name: 'Reveal', exact: true }).click();
		await expect.element(keyInput()).toHaveAttribute('type', 'text');
		await expect.element(keyInput()).toHaveValue(PASTED_KEY);

		await page.getByRole('button', { name: 'Hide', exact: true }).click();
		await expect.element(keyInput()).toHaveAttribute('type', 'password');
	});

	it('explains when there is no usable key', async () => {
		mockModels([]);
		await openDialog();

		await expect
			.element(
				page.getByText('In order to test the given provider, you will need to provide an API key.')
			)
			.toBeVisible();
		await expect.element(page.getByRole('button', { name: 'Send' })).toBeDisabled();
	});

	it('sends the test message and shows the streamed reply with its duration', async () => {
		mockModels();
		let body: Record<string, unknown> | undefined;
		worker.use(
			http.post('/api/llm-gateway/admin/providers/openai/tester/chat', async ({ request }) => {
				body = (await request.json()) as Record<string, unknown>;
				return sse(
					{ type: 'text_delta', delta: 'Hel' },
					{ type: 'text_delta', delta: 'lo!' },
					{
						type: 'reply',
						reply: 'Hello!',
						provider: 'openai',
						servedModel: 'gpt-5-mini',
						apiKey: 'ok1-1-2-*****',
						durationMs: 321
					}
				);
			})
		);
		await openDialog();
		await expect
			.element(
				page.getByText(
					'Paste one of your API keys with LLM Gateway access, or generate a new one. The test is sent with this key.'
				)
			)
			.toBeVisible();
		await keyInput().fill(PASTED_KEY);
		await page.getByRole('button', { name: 'Send' }).click();

		await expect.element(page.getByText('Hello!')).toBeInTheDocument();
		await expect.element(page.getByText('321 ms')).toBeInTheDocument();
		await expect.element(page.getByText('Served by openai/gpt-5-mini')).toBeInTheDocument();
		await expect.element(page.getByText('Sent with ok1-1-2-*****')).toBeInTheDocument();
		expect(body).toEqual({ model: 'm1gpt', apiKey: PASTED_KEY, message: 'say hello' });
	});

	it('shows duration in milliseconds, seconds, or minutes', async () => {
		mockModels();
		const durations = [30_000, 300_000];
		worker.use(
			http.post('/api/llm-gateway/admin/providers/openai/tester/chat', () =>
				sse({ type: 'reply', reply: 'Done', durationMs: durations.shift() })
			)
		);
		await openWithKey();
		await page.getByRole('button', { name: 'Send' }).click();

		await expect.element(page.getByText('30s')).toBeInTheDocument();

		await page.getByRole('button', { name: 'Send' }).click();
		await expect.element(page.getByText('5m')).toBeInTheDocument();
		await expect.element(page.getByText('30s')).not.toBeInTheDocument();
	});

	it('shows the latest run and keeps earlier runs on tabs', async () => {
		mockModels();
		worker.use(
			http.post('/api/llm-gateway/admin/providers/openai/tester/chat', async ({ request }) => {
				const body = (await request.json()) as { message: string };
				return sse({
					type: 'reply',
					reply: body.message === 'say hello' ? 'Hello!' : 'Goodbye!',
					durationMs: 10
				});
			})
		);
		await openWithKey();
		await page.getByRole('button', { name: 'Send' }).click();

		await expect.element(page.getByText('Hello!')).toBeInTheDocument();
		await expect
			.element(page.getByRole('tab', { name: 'Run 1' }))
			.toHaveAttribute('aria-selected', 'true');

		await page.getByRole('textbox', { name: 'Message' }).fill('second try');
		await page.getByRole('button', { name: 'Send' }).click();

		await expect.element(page.getByText('Goodbye!')).toBeInTheDocument();
		await expect.element(page.getByText('Hello!')).not.toBeInTheDocument();
		await expect
			.element(page.getByRole('tab', { name: 'Run 2' }))
			.toHaveAttribute('aria-selected', 'true');

		await page.getByRole('tab', { name: 'Run 1' }).click();
		await expect.element(page.getByText('Hello!')).toBeInTheDocument();
		await expect.element(page.getByText('Goodbye!')).not.toBeInTheDocument();

		await page.getByRole('button', { name: 'Send' }).click();
		await expect
			.element(page.getByRole('tab', { name: 'Run 3' }))
			.toHaveAttribute('aria-selected', 'true');
		await expect.element(page.getByText('Hello!')).not.toBeInTheDocument();
	});

	it('shows the upstream error as returned', async () => {
		mockModels();
		const upstream = '{"error":{"message":"Incorrect API key provided"}}';
		worker.use(
			http.post('/api/llm-gateway/admin/providers/openai/tester/chat', () =>
				sse({
					type: 'error',
					status: 401,
					error: upstream,
					apiKey: 'ok1-1-2-*****',
					durationMs: 12
				})
			)
		);
		await openWithKey();
		await page.getByRole('button', { name: 'Send' }).click();

		await expect.element(page.getByText('Request failed with status 401')).toBeInTheDocument();
		await expect.element(page.getByText(upstream)).toBeInTheDocument();
		await expect.element(page.getByText('12 ms')).toBeInTheDocument();
		await expect.element(page.getByText('Sent with ok1-1-2-*****')).toBeInTheDocument();
	});

	it('keeps a finished reply when the connection fails afterwards', async () => {
		mockModels();
		worker.use(
			http.post('/api/llm-gateway/admin/providers/openai/tester/chat', () => {
				const encoder = new TextEncoder();
				const body = new ReadableStream<Uint8Array>({
					start(controller) {
						const reply = { type: 'reply', reply: 'Hello!', durationMs: 5 };
						controller.enqueue(encoder.encode(`data: ${JSON.stringify(reply)}\n\n`));
						// The connection resets after the terminal event.
						setTimeout(() => controller.error(new Error('connection reset')), 50);
					}
				});
				return new HttpResponse(body, { headers: { 'Content-Type': 'text/event-stream' } });
			})
		);
		await openWithKey();
		await page.getByRole('button', { name: 'Send' }).click();

		await expect.element(page.getByText('Hello!')).toBeInTheDocument();
		// Wait past the reset, then check the run still shows its reply.
		await new Promise((resolve) => setTimeout(resolve, 150));
		await expect.element(page.getByText('Hello!')).toBeInTheDocument();
		await expect.element(page.getByText('Request failed')).not.toBeInTheDocument();
		await expect.element(page.getByText('5 ms')).toBeInTheDocument();
	});

	it('shows a rejected request', async () => {
		mockModels();
		worker.use(
			http.post(
				'/api/llm-gateway/admin/providers/openai/tester/chat',
				() => new HttpResponse('API key "default key" is revoked', { status: 400 })
			)
		);
		await openWithKey();
		await page.getByRole('button', { name: 'Send' }).click();

		await expect.element(page.getByText('API key "default key" is revoked')).toBeInTheDocument();
	});

	it('generates an LLM gateway key, reveals it once, and fills it in', async () => {
		mockModels([]);
		let created: Record<string, unknown> | undefined;
		let body: Record<string, unknown> | undefined;
		worker.use(
			http.post('/api/api-keys', async ({ request }) => {
				created = (await request.json()) as Record<string, unknown>;
				return HttpResponse.json({
					...apiKey(5, String(created.name), { expiresAt: created.expiresAt }),
					key: 'ok1-1-5-generated'
				});
			}),
			http.post('/api/llm-gateway/admin/providers/openai/tester/chat', async ({ request }) => {
				body = (await request.json()) as Record<string, unknown>;
				return sse({ type: 'reply', reply: 'Hi', durationMs: 1 });
			})
		);
		await openDialog();
		await page.getByRole('button', { name: 'Generate Key' }).click();

		await expect.element(keyInput()).toHaveValue('ok1-1-5-generated');
		await expect.element(page.getByText('Save this key now')).toBeVisible();
		await expect
			.element(page.getByRole('textbox', { name: 'Your API Key Copy' }))
			.toHaveValue('ok1-1-5-generated');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect
			.poll(() => body)
			.toEqual({ model: 'm1gpt', apiKey: 'ok1-1-5-generated', message: 'say hello' });
		expect(created).toMatchObject({ canAccessLLMProxy: true, mcpServerIds: [] });
	});

	it('offers key management when a usable LLM key already exists', async () => {
		mockModels([apiKey(1, 'existing')]);
		let created: Record<string, unknown> | undefined;
		worker.use(
			http.post('/api/api-keys', async ({ request }) => {
				created = (await request.json()) as Record<string, unknown>;
				return HttpResponse.json({
					...apiKey(6, 'new test key'),
					key: 'ok1-1-6-generated'
				});
			})
		);
		await openDialog();

		await expect.element(page.getByRole('link', { name: 'Manage API Keys' })).toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Generate Key', exact: true }))
			.not.toBeInTheDocument();

		await page.getByRole('button', { name: 'Row actions' }).click();
		await page.getByRole('button', { name: 'Generate New Key' }).click();

		await expect.element(keyInput()).toHaveValue('ok1-1-6-generated');
		await expect.element(page.getByText('Save this key now')).toBeVisible();
		expect(created).toMatchObject({ canAccessLLMProxy: true, mcpServerIds: [] });
	});

	it('drops a key generated after the dialog was reset', async () => {
		mockModels([]);
		let release: () => void = () => {};
		const released = new Promise<void>((resolve) => (release = resolve));
		let requested = false;
		let responded = false;
		worker.use(
			http.post('/api/api-keys', async () => {
				requested = true;
				await released;
				responded = true;
				return HttpResponse.json({ ...apiKey(7, 'late'), key: 'ok1-1-7-late' });
			})
		);
		const { component } = await openDialog();
		await page.getByRole('button', { name: 'Generate Key' }).click();
		await expect.poll(() => requested).toBe(true);

		await component.open('openai');
		release();

		await expect.poll(() => responded).toBe(true);
		await expect
			.element(
				page.getByText('In order to test the given provider, you will need to provide an API key.')
			)
			.toBeVisible();
		await expect.element(page.getByText('late')).not.toBeInTheDocument();
		await expect.element(page.getByText('Save this key now')).not.toBeInTheDocument();
	});

	it('hides the revealed key when the dialog is reopened', async () => {
		mockModels([]);
		worker.use(
			http.post('/api/api-keys', () =>
				HttpResponse.json({ ...apiKey(8, 'once'), key: 'ok1-1-8-once' })
			)
		);
		const { component } = await openDialog();
		await page.getByRole('button', { name: 'Generate Key' }).click();
		await expect.element(page.getByText('Save this key now')).toBeVisible();

		await component.open('openai');

		await expect.element(page.getByText('Save this key now')).not.toBeInTheDocument();
		await expect.element(keyInput()).toHaveValue('');
	});

	it('blocks messages longer than the server byte limit', async () => {
		mockModels();
		await openWithKey();

		// 1366 three-byte characters fit the character limit but exceed 4096 bytes.
		await page.getByRole('textbox', { name: 'Message' }).fill('あ'.repeat(1366));
		await expect.element(page.getByRole('button', { name: 'Send' })).toBeDisabled();
		await expect
			.element(page.getByText('Message is too long. Please reduce size of message and try again.'))
			.toBeVisible();

		await page.getByRole('textbox', { name: 'Message' }).fill('あ'.repeat(1365));
		await expect.element(page.getByRole('button', { name: 'Send' })).toBeEnabled();
		await expect.element(page.getByText('Message is too long.')).not.toBeInTheDocument();
	});
});
