import type { DefaultModelAlias, MCPCatalogServer, Model, Version } from '$lib/services';
import {
	MCPTesterSession,
	normalizeTesterSection,
	testerChatAvailability,
	testerConnectionKey
} from './tester.svelte';
import { Client } from '@modelcontextprotocol/sdk/client/index.js';
import type { GetPromptResult, ReadResourceResult } from '@modelcontextprotocol/sdk/types.js';
import { describe, expect, it, vi } from 'vitest';

const server = {
	id: 'ms1tester',
	configured: true,
	deploymentStatus: 'Available',
	manifest: {
		name: 'Tester Server',
		runtime: 'remote',
		serverUserType: 'singleUser'
	}
} as unknown as MCPCatalogServer;

interface MCPRequest {
	id?: string | number;
	method: string;
	params?: Record<string, unknown>;
}

function readyFetch(
	capabilities: Record<string, unknown> = {},
	handleRequest?: (request: MCPRequest) => Response | undefined
) {
	return vi.fn<typeof fetch>(async (_input, init) => {
		if (init?.method === 'GET') {
			return new Response(null, { status: 405 });
		}

		const request = JSON.parse(String(init?.body)) as MCPRequest;
		const handled = handleRequest?.(request);
		if (handled) return handled;
		if (request.method === 'initialize') {
			return Response.json(
				{
					jsonrpc: '2.0',
					id: request.id,
					result: {
						protocolVersion: request.params?.protocolVersion,
						capabilities,
						serverInfo: { name: 'tester-server', version: '1.0.0' }
					}
				},
				{ headers: { 'Mcp-Session-Id': 'tester-session' } }
			);
		}
		if (request.method === 'notifications/initialized') {
			return new Response(null, { status: 202 });
		}
		return new Response('unexpected MCP request', { status: 500 });
	});
}

describe('tool response diagnostics', () => {
	it.each(['direct', 'chat'] as const)(
		'preserves the raw response when %s tool output validation fails',
		async (mode) => {
			const response = {
				content: [
					{
						type: 'text',
						text: '{"code":"no_subscription","message":"Plan does not include MCP access."}'
					}
				]
			};
			let envelope: unknown;
			const session = new MCPTesterSession(
				server,
				{ name: 'tester', version: 'test' },
				readyFetch({ tools: {} }, (request) => {
					if (request.method === 'tools/list')
						return Response.json({
							jsonrpc: '2.0',
							id: request.id,
							result: {
								tools: [
									{
										name: 'audience_research',
										inputSchema: { type: 'object' },
										outputSchema: { type: 'object' }
									}
								]
							}
						});
					if (request.method === 'tools/call') {
						envelope = { jsonrpc: '2.0', id: request.id, result: response };
						// Clearing the log while awaiting the response must not break capture.
						session.log.clear();
						return Response.json(envelope);
					}
				})
			);
			await session.initialize();
			await session.loadTools();
			const result =
				mode === 'direct'
					? await session.callTool('audience_research', {})
					: await session.callChatTool('audience_research', {}, new AbortController().signal);
			expect(result.message).toContain('did not return structured content');
			expect(result.details).toMatchObject({ name: 'McpError', code: -32600 });
			expect(result.value).toBeUndefined();
			for (let index = 0; index < 600; index++) {
				session.log.recordMessage('incoming', { jsonrpc: '2.0', method: 'notifications/message' });
			}
			expect(session.log.dropped).toBeGreaterThan(0);
			expect(result.rawResponse).toEqual(envelope);
			session.log.clear();
			expect(result.rawResponse).toEqual(envelope);
			session.close();
		}
	);

	it.each(['direct', 'chat'] as const)(
		'preserves JSON-RPC errors for %s calls without retaining them for a later failed request',
		async (mode) => {
			let failTransport = false;
			let envelope: unknown;
			const session = new MCPTesterSession(
				server,
				{ name: 'tester', version: 'test' },
				readyFetch({ tools: {} }, (request) => {
					if (request.method !== 'tools/call') return;
					if (failTransport) return new Response('Forbidden', { status: 403 });
					envelope = {
						jsonrpc: '2.0',
						id: request.id,
						error: { code: -32602, message: 'Invalid arguments', data: { field: 'query' } }
					};
					return Response.json(envelope);
				})
			);
			await session.initialize();
			const call = () =>
				mode === 'direct'
					? session.callTool('lookup', {})
					: session.callChatTool('lookup', {}, new AbortController().signal);
			const first = await call();
			expect(first.details).toMatchObject({ code: -32602, data: { field: 'query' } });
			expect(first.rawResponse).toEqual(envelope);
			failTransport = true;
			const second = await call();
			expect(second.status).toBe('denied');
			expect(second.rawResponse).toBeUndefined();
			expect(first.rawResponse).toEqual(envelope);
			session.close();
		}
	);

	it('does not attach a response to a timed-out tool call', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'tester', version: 'test' },
			readyFetch({ tools: {} }, (request) => {
				if (request.method === 'tools/call') return new Response(null, { status: 202 });
			})
		);
		await session.initialize();
		const callTool = session.client.callTool.bind(session.client);
		vi.spyOn(session.client, 'callTool').mockImplementation((params, schema, options) =>
			callTool(params, schema, { ...options, timeout: 1 })
		);
		const result = await session.callTool('lookup', {});
		expect(result.status).toBe('timeout');
		expect(result.rawResponse).toBeUndefined();
		session.close();
	});

	it('does not attach a response to a cancelled tool call', async () => {
		const fetcher = readyFetch({ tools: {} });
		const original = fetcher.getMockImplementation()!;
		let sent = false;
		fetcher.mockImplementation(async (input, init) => {
			if (init?.method === 'POST' && JSON.parse(String(init.body)).method === 'tools/call') {
				sent = true;
				return new Promise<Response>((_resolve, reject) => {
					init.signal?.addEventListener(
						'abort',
						() => reject(new DOMException('Cancelled', 'AbortError')),
						{ once: true }
					);
				});
			}
			return original(input, init);
		});
		const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
		await session.initialize();
		const pending = session.callTool('lookup', {});
		await vi.waitFor(() => expect(sent).toBe(true));
		session.cancelActiveWorkflow();
		const result = await pending;
		expect(result.status).toBe('cancelled');
		expect(result.rawResponse).toBeUndefined();
		session.close();
	});
});

describe('partial tool discovery', () => {
	it('preserves the cached list and its diagnostics when a refresh is cancelled', async () => {
		const fetcher = readyFetch({ tools: {} }, (request) => {
			if (request.method !== 'tools/list') return;
			return Response.json({
				jsonrpc: '2.0',
				id: request.id,
				result: {
					tools: [
						{ name: 'retained', inputSchema: { type: 'object' } },
						{ name: 'rejected', inputSchema: { type: 'array' } }
					]
				}
			});
		});
		const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
		await session.initialize();
		await session.loadTools();
		const diagnostics = [...session.toolDiscoveryIssues];
		const original = fetcher.getMockImplementation()!;
		let pending = false;
		fetcher.mockImplementation(async (input, init) => {
			if (typeof init?.body === 'string' && JSON.parse(init.body).method === 'tools/list') {
				pending = true;
				return new Promise<Response>((_resolve, reject) => {
					init.signal?.addEventListener(
						'abort',
						() => reject(new DOMException('Cancelled', 'AbortError')),
						{ once: true }
					);
				});
			}
			return original(input, init);
		});
		const refresh = session.loadTools(true);
		await vi.waitFor(() => expect(pending).toBe(true));
		session.cancelActiveWorkflow();
		await refresh;
		expect(session.cache.tools.items.map((tool) => tool.name)).toEqual(['retained']);
		expect(session.toolDiscoveryIssues).toEqual(diagnostics);
		session.close();
	});

	it('retains valid tools across pages and the original malformed entries in the MCP log', async () => {
		const fetcher = readyFetch({ tools: {} }, (request) => {
			if (request.method !== 'tools/list') return;
			return Response.json({
				jsonrpc: '2.0',
				id: request.id,
				result: request.params?.cursor
					? { tools: [null, { name: 'second', inputSchema: { type: 'object' } }] }
					: {
							tools: [
								{ name: 'first', inputSchema: { type: 'object' } },
								{
									name: 'add_issue_comment',
									inputSchema: { type: 'object' },
									outputSchema: { oneOf: [{ type: 'null' }, { type: 'object' }] }
								}
							],
							nextCursor: 'next-page'
						}
			});
		});
		const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
		await session.initialize();
		await session.loadTools();

		expect(session.cache.tools.error).toBeUndefined();
		expect(session.cache.tools.items.map((tool) => tool.name)).toEqual(['first', 'second']);
		expect(session.toolDiscoveryIssues).toMatchObject([
			{ name: 'add_issue_comment', index: 1, issues: [{ path: ['outputSchema', 'type'] }] },
			{ index: 0, cursor: 'next-page' }
		]);
		expect(
			session.log.entries.some(
				(entry) =>
					entry.direction === 'incoming' && JSON.stringify(entry.message).includes('"oneOf"')
			)
		).toBe(true);
		session.close();
	});

	it('replaces diagnostics on refresh and clears stale tools when every entry becomes invalid', async () => {
		let malformed = false;
		const session = new MCPTesterSession(
			server,
			{ name: 'tester', version: 'test' },
			readyFetch({ tools: {} }, (request) => {
				if (request.method !== 'tools/list') return;
				return Response.json({
					jsonrpc: '2.0',
					id: request.id,
					result: {
						tools: [{ name: 'lookup', inputSchema: { type: malformed ? 'array' : 'object' } }]
					}
				});
			})
		);
		await session.initialize();
		await session.loadTools();
		expect(session.cache.tools.items).toHaveLength(1);
		malformed = true;
		await session.loadTools(true);
		expect(session.cache.tools.items).toEqual([]);
		expect(session.cache.tools.loaded).toBe(false);
		expect(session.cache.tools.error).toContain('every returned tool');
		expect(session.toolDiscoveryIssues).toHaveLength(1);
		expect(session.cache.tools.errorDetails).toMatchObject({ cause: [{ name: 'lookup' }] });
		malformed = false;
		await session.loadTools(true);
		expect(session.toolDiscoveryIssues).toEqual([]);
		expect(session.cache.tools.errorDetails).toBeUndefined();
		expect(session.cache.tools.error).toBeUndefined();
		session.close();
	});

	it.each([
		{ tools: [], succeeds: true },
		{ tools: null, succeeds: false },
		{ tools: { name: 'not-an-array' }, succeeds: false }
	])(
		'keeps empty lists valid and rejects malformed list envelopes: $tools',
		async ({ tools, succeeds }) => {
			const session = new MCPTesterSession(
				server,
				{ name: 'tester', version: 'test' },
				readyFetch({ tools: {} }, (request) => {
					if (request.method !== 'tools/list') return;
					return Response.json({ jsonrpc: '2.0', id: request.id, result: { tools } });
				})
			);
			await session.initialize();
			await session.loadTools();
			expect(session.cache.tools.loaded).toBe(succeeds);
			expect(Boolean(session.cache.tools.error)).toBe(!succeeds);
			expect(session.toolDiscoveryIssues).toEqual([]);
			session.close();
		}
	);

	it('keeps SDK output validation and task metadata for retained tools', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'tester', version: 'test' },
			readyFetch({ tools: {}, tasks: { requests: { tools: { call: {} } } } }, (request) => {
				if (request.method === 'tools/list')
					return Response.json({
						jsonrpc: '2.0',
						id: request.id,
						result: {
							tools: [
								{ name: 'bad', inputSchema: { type: 'object' }, outputSchema: { type: 'array' } },
								{
									name: 'lookup',
									inputSchema: { type: 'object' },
									outputSchema: {
										type: 'object',
										properties: { value: { type: 'string' } },
										required: ['value']
									}
								},
								{
									name: 'task',
									inputSchema: { type: 'object' },
									execution: { taskSupport: 'required' }
								}
							]
						}
					});
				if (request.method === 'tools/call')
					return Response.json({
						jsonrpc: '2.0',
						id: request.id,
						result: { content: [], structuredContent: { value: 42 } }
					});
			})
		);
		await session.initialize();
		await session.loadTools();
		const result = await session.callTool('lookup', {});
		expect(result.status).toBe('transport-error');
		expect(result.message).toContain('output schema');
		expect(result.details).toMatchObject({ code: -32602 });
		expect(result.rawResponse).toMatchObject({
			result: { content: [], structuredContent: { value: 42 } }
		});
		const task = await session.callTool('task', {});
		expect(task.message).toContain('requires task-based execution');
		expect(task.rawResponse).toBeUndefined();
		session.close();
	});
});

describe('testerConnectionKey', () => {
	it('keeps the same connection key when only unrelated server fields change', () => {
		expect(testerConnectionKey(undefined)).toBeUndefined();
		expect(
			testerConnectionKey({
				...server,
				created: '2026-09-14T00:00:00Z',
				updated: '2026-09-14T00:00:00Z',
				manifest: { ...server.manifest, name: 'Renamed Tester Server' }
			} as MCPCatalogServer)
		).toBe(testerConnectionKey(server));
	});

	it('changes the connection key when session identity fields change', () => {
		expect(testerConnectionKey({ ...server, id: 'ms2tester' } as MCPCatalogServer)).not.toBe(
			testerConnectionKey(server)
		);
		expect(testerConnectionKey({ ...server, configured: false } as MCPCatalogServer)).not.toBe(
			testerConnectionKey(server)
		);
		expect(
			testerConnectionKey({ ...server, missingOAuthCredentials: true } as MCPCatalogServer)
		).not.toBe(testerConnectionKey(server));
		expect(
			testerConnectionKey({ ...server, deploymentStatus: 'Unavailable' } as MCPCatalogServer)
		).not.toBe(testerConnectionKey(server));
	});
});

describe('testerChatAvailability', () => {
	const aliases = [{ alias: 'llm', model: 'm1default' }] as DefaultModelAlias[];
	const models = [{ id: 'm1default', active: true }] as Model[];

	it('uses the model service when no provider is configured', () => {
		expect(
			testerChatAvailability(
				{ hasModelProvider: false, hasValidLicense: true, mcpTesterModelProxyAvailable: true },
				[],
				[]
			)
		).toEqual({ available: true, unavailableMessage: '' });
	});

	it.each([
		{
			name: 'an unlicensed installation',
			version: { hasModelProvider: false, hasValidLicense: false },
			message:
				'The chat feature is managed by your administrator. Contact your Obot admin to enable access.'
		},
		{
			name: 'a disabled model service',
			version: {
				hasModelProvider: false,
				hasValidLicense: true,
				mcpTesterModelProxyAvailable: false
			},
			message: 'The MCP Tester model service is disabled or unavailable. Contact an administrator.'
		},
		{
			name: 'unreadable model configuration',
			version: { hasModelProvider: null, hasValidLicense: true },
			message: 'Model configuration is unavailable or changing. Try again later.'
		}
	])('refuses Chat for $name even with a usable default model', ({ version, message }) => {
		expect(testerChatAvailability(version as Version, aliases, models)).toEqual({
			available: false,
			unavailableMessage: message
		});
	});

	it('falls back to the default model alias when a provider is configured', () => {
		const version = { hasModelProvider: true, hasValidLicense: false } as Version;

		expect(testerChatAvailability(version, aliases, models).available).toBe(true);
		expect(testerChatAvailability(version, [], [])).toEqual({
			available: false,
			unavailableMessage: 'No default llm model is configured. Configure one to use Chat.'
		});
		expect(
			testerChatAvailability(version, aliases, [{ id: 'm1default', active: false }] as Model[])
		).toEqual({
			available: false,
			unavailableMessage:
				'The configured default llm model is inactive or unavailable to your account.'
		});
	});

	it('keeps the pre-model-service behavior when the version response is unavailable', () => {
		expect(testerChatAvailability({}, aliases, models).available).toBe(true);
		expect(testerChatAvailability({}, [], []).available).toBe(false);
	});
});

describe('MCPTesterSession', () => {
	it('defaults missing and invalid tab values to tools', () => {
		expect(normalizeTesterSection(undefined)).toBe('tools');
		expect(normalizeTesterSection('invalid')).toBe('tools');
		expect(normalizeTesterSection('chat')).toBe('chat');
		expect(normalizeTesterSection('logs')).toBe('logs');
		expect(normalizeTesterSection('resources')).toBe('resources');
	});

	it('uses the official SDK with tester identity, form elicitation only, and memory-only state', async () => {
		const fetcher = readyFetch();
		const localGet = vi.spyOn(Storage.prototype, 'getItem');
		const localSet = vi.spyOn(Storage.prototype, 'setItem');
		const localRemove = vi.spyOn(Storage.prototype, 'removeItem');
		const sessionGet = vi.spyOn(sessionStorage, 'getItem');
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: '1.2.3' },
			fetcher
		);

		expect(session.client).toBeInstanceOf(Client);
		await session.initialize();

		const initializeCall = fetcher.mock.calls.find(([, init]) => {
			if (typeof init?.body !== 'string') return false;
			return (JSON.parse(init.body) as MCPRequest).method === 'initialize';
		});
		expect(initializeCall).toBeDefined();
		const initialize = JSON.parse(String(initializeCall?.[1]?.body)) as MCPRequest;
		expect(initialize.params?.clientInfo).toEqual({
			name: 'obot-mcp-tester',
			version: '1.2.3'
		});
		expect(initialize.params?.capabilities).toEqual({ elicitation: { form: {} } });
		expect(new URL(String(initializeCall?.[0])).searchParams.get('method')).toBe('initialize');
		expect(initializeCall?.[1]?.credentials).toBe('same-origin');
		expect(localGet).not.toHaveBeenCalled();
		expect(localSet).not.toHaveBeenCalled();
		expect(localRemove).not.toHaveBeenCalled();
		expect(sessionGet).not.toHaveBeenCalled();

		const signal = initializeCall?.[1]?.signal;
		session.close();
		expect(signal?.aborted).toBe(true);
		expect(localRemove).not.toHaveBeenCalled();
	});

	it('uses typed SDK list calls to follow cursors and retain raw pages', async () => {
		let page = 0;
		const fetcher = readyFetch({ tools: {} }, (request) => {
			if (request.method !== 'tools/list') return;
			page += 1;
			return Response.json({
				jsonrpc: '2.0',
				id: request.id,
				result:
					page === 1
						? {
								tools: [{ name: 'first', inputSchema: { type: 'object' } }],
								nextCursor: 'next-page'
							}
						: { tools: [{ name: 'second', inputSchema: { type: 'object' } }] }
			});
		});
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			fetcher
		);
		await session.initialize();

		const result = await session.listTools();

		expect(result.items.map((tool) => tool.name)).toEqual(['first', 'second']);
		expect(result.pages).toHaveLength(2);
		const listRequests = fetcher.mock.calls
			.filter(([, init]) => {
				if (typeof init?.body !== 'string') return false;
				return (JSON.parse(init.body) as MCPRequest).method === 'tools/list';
			})
			.map(([, init]) => (JSON.parse(String(init?.body)) as MCPRequest).params);
		expect(listRequests).toEqual([{}, { cursor: 'next-page' }]);
		session.close();
	});

	it('stops paging when a server repeats a cursor instead of looping forever', async () => {
		const fetcher = readyFetch({ tools: {} }, (request) => {
			if (request.method !== 'tools/list') return;
			return Response.json({
				jsonrpc: '2.0',
				id: request.id,
				result: {
					tools: [{ name: 'looping', inputSchema: { type: 'object' } }],
					nextCursor: 'same-page'
				}
			});
		});
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			fetcher
		);
		await session.initialize();

		await expect(session.listTools()).rejects.toThrow(/repeated pagination cursor/);

		const listRequests = fetcher.mock.calls.filter(([, init]) => {
			if (typeof init?.body !== 'string') return false;
			return (JSON.parse(init.body) as MCPRequest).method === 'tools/list';
		});
		expect(listRequests).toHaveLength(2);
		session.close();
	});

	it('loads advertised capabilities lazily, caches them, and refreshes on request', async () => {
		let listCalls = 0;
		const fetcher = readyFetch({ prompts: {} }, (request) => {
			if (request.method !== 'prompts/list') return;
			listCalls += 1;
			return Response.json({
				jsonrpc: '2.0',
				id: request.id,
				result: { prompts: [{ name: `prompt-${listCalls}` }] }
			});
		});
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			fetcher
		);
		await session.initialize();

		expect(listCalls).toBe(0);
		await session.loadPrompts();
		await session.loadPrompts();
		expect(listCalls).toBe(1);
		expect(session.cache.prompts.items[0]?.name).toBe('prompt-1');

		await session.loadPrompts(true);
		expect(listCalls).toBe(2);
		expect(session.cache.prompts.items[0]?.name).toBe('prompt-2');
		session.close();
	});

	it('marks unadvertised capabilities unsupported without issuing a list request', async () => {
		const fetcher = readyFetch();
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			fetcher
		);
		await session.initialize();
		await session.loadResources();

		expect(session.cache.resources.unsupported).toBe(true);
		expect(
			fetcher.mock.calls.some(([, init]) => String(init?.body).includes('resources/list'))
		).toBe(false);
		session.close();
	});

	it('stages only supported prompt and resource text within the 100 KiB limit', () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>()
		);
		const prompt = {
			messages: [
				{ role: 'user', content: { type: 'text', text: 'first' } },
				{ role: 'assistant', content: { type: 'text', text: 'second' } }
			]
		} as GetPromptResult;
		const resource = {
			contents: [{ uri: 'file:///guide.txt', mimeType: 'text/plain', text: 'guide' }]
		} as ReadResourceResult;

		expect(session.stagePrompt('ordered', prompt)).toEqual({ ok: true });
		expect(session.stageResource('guide', resource)).toEqual({ ok: true });
		expect(session.stagedContext).toHaveLength(2);
		expect(session.stagedContext[0]).toMatchObject({ type: 'prompt', messages: prompt.messages });
		expect(
			session.stageResource('binary', {
				contents: [{ uri: 'file:///image.png', mimeType: 'image/png', blob: 'AAAA' }]
			} as ReadResourceResult)
		).toMatchObject({ ok: false });
		expect(
			session.stagePrompt('oversized', {
				messages: [{ role: 'user', content: { type: 'text', text: 'x'.repeat(100 * 1024 + 1) } }]
			} as GetPromptResult)
		).toMatchObject({ ok: false, message: expect.stringContaining('100 KiB') });
		expect(session.stagePrompt('empty', { messages: [] } as GetPromptResult)).toMatchObject({
			ok: false
		});
		expect(session.stageResource('empty', { contents: [] } as ReadResourceResult)).toMatchObject({
			ok: false
		});
		expect(session.stagedContext).toHaveLength(2);
		session.close();
	});

	it('sizes staged resources by the representation the backend measures', () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>()
		);
		// "Resource: file:///guide.txt" + "\nMIME type: text/plain" + "\n\n" = 51 bytes of metadata
		// that the backend counts and the text alone does not.
		const metadataBytes = 51;
		const resource = (textBytes: number) =>
			({
				contents: [
					{ uri: 'file:///guide.txt', mimeType: 'text/plain', text: 'x'.repeat(textBytes) }
				]
			}) as ReadResourceResult;

		expect(session.stageResource('exact', resource(100 * 1024 - metadataBytes))).toEqual({
			ok: true
		});
		// Text alone still fits, but the serialized block does not.
		expect(session.stageResource('over', resource(100 * 1024 - metadataBytes + 1))).toMatchObject({
			ok: false,
			message: expect.stringContaining('100 KiB')
		});
		expect(session.stagedContext).toHaveLength(1);
		session.close();
	});

	it('holds the workflow token until a cancelled operation settles', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			readyFetch()
		);
		await session.initialize();

		let rejectOperation: ((reason: unknown) => void) | undefined;
		const pending = session.executeDirect(
			'slow call',
			() =>
				new Promise((_resolve, reject) => {
					rejectOperation = reject;
				})
		);
		expect(session.activeWorkflow).toBeDefined();

		session.cancelActiveWorkflow();
		expect(session.activeWorkflow).toBeDefined();
		expect(() => session.beginWorkflow('direct', 'second call')).toThrow(
			/while slow call is active/
		);

		rejectOperation?.(new DOMException('Aborted', 'AbortError'));
		await pending;
		expect(session.activeWorkflow).toBeUndefined();
		session.close();
	});

	it('creates a fresh SDK connection when initialization is retried', async () => {
		let initializeAttempts = 0;
		const fetcher = readyFetch({}, (request) => {
			if (request.method === 'initialize' && initializeAttempts++ === 0) {
				return new Response('server unavailable', { status: 503 });
			}
		});
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			fetcher
		);

		await session.initialize();
		expect(session.status).toBe('unhealthy');

		await session.initialize(true);
		expect(session.status).toBe('ready');
		expect(initializeAttempts).toBe(2);
		session.close();
	});

	it('coordinates one workflow and cancels it during teardown', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			readyFetch()
		);
		await session.initialize();
		expect(session.status).toBe('ready');

		const workflow = session.beginWorkflow('direct', 'tool call');
		expect(() => session.beginWorkflow('chat', 'chat turn')).toThrow(/tool call is active/);
		session.close();

		expect(workflow.abort.signal.aborted).toBe(true);
		expect(session.status).toBe('closed');
		expect(session.activeWorkflow).toBeUndefined();
		expect(session.cache.tools.items).toEqual([]);
	});

	it('classifies setup, health, authentication, and access states', async () => {
		const setup = new MCPTesterSession(
			{ ...server, configured: false },
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>()
		);
		await setup.initialize();
		expect(setup.status).toBe('setup-required');

		const reauthenticate = new MCPTesterSession(
			{ ...server, configured: false, missingOAuthCredentials: true },
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>()
		);
		await reauthenticate.initialize();
		expect(reauthenticate.status).toBe('reauthentication-required');

		const unhealthy = new MCPTesterSession(
			{ ...server, deploymentStatus: 'Unavailable' },
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>()
		);
		await unhealthy.initialize();
		expect(unhealthy.status).toBe('unhealthy');

		const denied = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>().mockResolvedValue(new Response('forbidden', { status: 403 }))
		);
		await denied.initialize();
		expect(denied.status).toBe('access-denied');

		const expiredAuthentication = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>().mockResolvedValue(new Response('unauthorized', { status: 401 }))
		);
		await expiredAuthentication.initialize();
		expect(expiredAuthentication.status).toBe('reauthentication-required');
	});
	it('records the initialize handshake in both directions', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			readyFetch()
		);
		await session.initialize();

		const methods = session.log.entries.map((entry) => `${entry.direction} ${entry.method}`);
		expect(methods).toContain('outgoing initialize');
		expect(methods).toContain('outgoing notifications/initialized');

		const initializeRequest = session.log.entries.find(
			(entry) => entry.kind === 'request' && entry.method === 'initialize'
		);
		expect(initializeRequest?.outcome).toBe('ok');
		expect(initializeRequest?.durationMs).toBeGreaterThanOrEqual(0);

		const initializeResponse = session.log.entries.find(
			(entry) => entry.id === initializeRequest?.responseEntryId
		);
		expect(initializeResponse?.direction).toBe('incoming');
		expect(initializeResponse?.kind).toBe('response');

		session.close();
	});

	it('logs a tool call issued through the session', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			readyFetch({ tools: {} }, (request) =>
				request.method === 'tools/call'
					? Response.json({
							jsonrpc: '2.0',
							id: request.id,
							result: { content: [{ type: 'text', text: 'ok' }] }
						})
					: undefined
			)
		);
		await session.initialize();
		await session.callTool('lookup', { query: 'a' });

		const call = session.log.entries.find(
			(entry) => entry.kind === 'request' && entry.method === 'tools/call'
		);
		expect(call?.direction).toBe('outgoing');
		expect(call?.outcome).toBe('ok');

		session.close();
	});

	it('clears the log when the connection is rebuilt', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			readyFetch()
		);
		await session.initialize();
		const before = session.log.entries.map((entry) => entry.id);
		expect(before.length).toBeGreaterThan(0);

		await session.initialize(true);

		// Nothing from the previous connection survives, but the new handshake is present
		// and its ids never collide with the cleared ones.
		const after = session.log.entries;
		expect(after.some((entry) => before.includes(entry.id))).toBe(false);
		expect(after.some((entry) => entry.method === 'initialize')).toBe(true);

		session.close();
	});

	it('records a transport error when the connection fails', async () => {
		const session = new MCPTesterSession(
			server,
			{ name: 'obot-mcp-tester', version: 'test' },
			vi.fn<typeof fetch>().mockResolvedValue(new Response('boom', { status: 500 }))
		);
		await session.initialize();

		expect(session.status).toBe('error');
		expect(session.log.entries.some((entry) => entry.event === 'error')).toBe(true);
		// The outgoing frame is recorded before the transport throws.
		expect(session.log.entries.some((entry) => entry.method === 'initialize')).toBe(true);

		session.close();
	});
});

describe('deferred tester authorization', () => {
	it.each(['initialize', 'tools/list', 'tools/call'])(
		'offers Obot authentication for a vMCP 401 without a scope ticket on %s',
		async (method) => {
			let challengedRequests = 0;
			const fetcher = readyFetch({ tools: {} }, (request) => {
				if (request.method === method) {
					challengedRequests++;
					return new Response('authentication required', { status: 401 });
				}
			});
			const session = new MCPTesterSession(
				{ ...server, id: 'vmcpi1tester', manifest: { ...server.manifest, runtime: 'vmcp' } },
				{ name: 'tester', version: 'test' },
				fetcher
			);

			try {
				await session.initialize();
				if (method === 'tools/list') await session.loadTools();
				if (method === 'tools/call') await session.callTool('protected', {});

				expect(session.status).toBe('reauthentication-required');
				expect(session.authorizationURL).toBeUndefined();
				expect(challengedRequests).toBe(1);
			} finally {
				session.close();
			}
		}
	);

	it.each(['initialize', 'tools/list', 'tools/call'])(
		'offers authentication for a scope challenge on %s without replaying it',
		async (method) => {
			const origin = window.location.origin;
			let challengedRequests = 0;
			const mcpFetch = readyFetch({ tools: {} }, (request) => {
				if (request.method === method) {
					challengedRequests++;
					return new Response(null, {
						status: 403,
						headers: {
							'WWW-Authenticate': `Bearer error="insufficient_scope", scope="obot:upstream:pending", resource_metadata="${origin}/.well-known/oauth-protected-resource/mcp-connect/${server.id}"`
						}
					});
				}
			});
			const fetcher: typeof fetch = async (input, init) => {
				const url = new URL(input instanceof Request ? input.url : String(input));
				if (url.pathname.startsWith('/.well-known/oauth-protected-resource')) {
					return Response.json({
						resource: `${origin}/mcp-connect/${server.id}`,
						authorization_servers: [origin]
					});
				}
				if (url.pathname === '/.well-known/oauth-authorization-server') {
					return Response.json({
						issuer: origin,
						authorization_endpoint: `${origin}/authorize`,
						token_endpoint: `${origin}/token`,
						registration_endpoint: `${origin}/register`,
						response_types_supported: ['code'],
						code_challenge_methods_supported: ['S256']
					});
				}
				if (url.pathname === '/register') {
					return Response.json(
						{ ...JSON.parse(String(init?.body)), client_id: 'tester' },
						{ status: 201 }
					);
				}
				return mcpFetch(input, init);
			};
			const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
			try {
				await session.initialize();
				if (method === 'tools/list') await session.loadTools();
				if (method === 'tools/call') await session.callTool('protected', {});

				expect(session.status).toBe('reauthentication-required');
				expect(new URL(session.authorizationURL!).searchParams.get('scope')).toBe(
					'obot:upstream:pending'
				);
				expect(challengedRequests).toBe(1);
			} finally {
				session.close();
			}
		}
	);
});

// elicitingFetch answers tools/call with an SSE stream that asks the client to confirm, then sends the tool's result
// once the client answers, the way a server that gates a write on user confirmation does.
function elicitingFetch(method: 'tools/call' | 'prompts/get' = 'tools/call') {
	const answers: Array<Record<string, unknown>> = [];
	let finish: ((answer: Record<string, unknown>) => void) | undefined;
	const encoder = new TextEncoder();
	const fetcher = readyFetch({ tools: {}, prompts: {} }, (request) => {
		if (request.method === method) {
			const callID = request.id;
			const body = new ReadableStream<Uint8Array>({
				start(controller) {
					const send = (message: unknown) =>
						controller.enqueue(
							encoder.encode(`event: message\ndata: ${JSON.stringify(message)}\n\n`)
						);
					send({
						jsonrpc: '2.0',
						id: 'confirm-1',
						method: 'elicitation/create',
						params: {
							mode: 'form',
							message: 'Trash this file?',
							requestedSchema: {
								type: 'object',
								properties: { confirm: { type: 'boolean', title: 'Confirm' } },
								required: ['confirm']
							}
						}
					});
					finish = (answer) => {
						const accepted =
							answer.action === 'accept' &&
							(answer.content as Record<string, unknown> | undefined)?.confirm === true;
						send({
							jsonrpc: '2.0',
							id: callID,
							result: { content: [{ type: 'text', text: accepted ? 'trashed' : 'kept' }] }
						});
						controller.close();
					};
				}
			});
			return new Response(body, { headers: { 'Content-Type': 'text/event-stream' } });
		}
		if (request.id === 'confirm-1' && 'result' in request) {
			const answer = (request as unknown as { result: Record<string, unknown> }).result;
			answers.push(answer);
			finish?.(answer);
			return new Response(null, { status: 202 });
		}
	});
	return { fetcher, answers };
}

describe('form elicitation', () => {
	it('cancels a pending request when a prompt request is cancelled', async () => {
		const { fetcher, answers } = elicitingFetch('prompts/get');
		const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
		await session.initialize();

		const pending = session.getPrompt('confirm', {});
		await vi.waitFor(() => expect(session.activeElicitation).toBeDefined());
		session.cancelActiveWorkflow();
		await pending;

		expect(session.activeElicitation).toBeUndefined();
		await vi.waitFor(() => expect(answers).toEqual([{ action: 'cancel' }]));
		session.close();
	});

	it('asks the user and returns their accepted answer to the server', async () => {
		const { fetcher, answers } = elicitingFetch();
		const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
		await session.initialize();

		const pending = session.callTool('trash_file', {});
		await vi.waitFor(() => expect(session.activeElicitation).toBeDefined());
		expect(session.activeElicitation?.message).toBe('Trash this file?');
		expect(session.activeElicitation?.requestedSchema.properties).toHaveProperty('confirm');

		session.respondToElicitation(session.activeElicitation!.id, {
			action: 'accept',
			content: { confirm: true }
		});
		const result = await pending;

		expect(answers).toEqual([{ action: 'accept', content: { confirm: true } }]);
		expect(result.value?.content).toEqual([{ type: 'text', text: 'trashed' }]);
		expect(session.activeElicitation).toBeUndefined();
		session.close();
	});

	it('returns a declined answer without content', async () => {
		const { fetcher, answers } = elicitingFetch();
		const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
		await session.initialize();

		const pending = session.callTool('trash_file', {});
		await vi.waitFor(() => expect(session.activeElicitation).toBeDefined());
		session.respondToElicitation(session.activeElicitation!.id, { action: 'decline' });
		const result = await pending;

		expect(answers).toEqual([{ action: 'decline' }]);
		expect(result.value?.content).toEqual([{ type: 'text', text: 'kept' }]);
		session.close();
	});

	it('cancels a pending request when the tool call is cancelled', async () => {
		const { fetcher, answers } = elicitingFetch();
		const session = new MCPTesterSession(server, { name: 'tester', version: 'test' }, fetcher);
		await session.initialize();

		const pending = session.callTool('trash_file', {});
		await vi.waitFor(() => expect(session.activeElicitation).toBeDefined());
		session.cancelActiveWorkflow();
		const result = await pending;

		expect(result.status).toBe('cancelled');
		expect(session.activeElicitation).toBeUndefined();
		await vi.waitFor(() => expect(answers).toEqual([{ action: 'cancel' }]));
		session.close();
	});
});
