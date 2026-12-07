const CHANNEL_NAME = 'obot-mcp-oauth-completion';
const MESSAGE_TYPE = 'mcp-oauth-complete';
const FAILURE_TYPE = 'mcp-oauth-failed';
// Each check can reach the upstream provider, so bursts of announcements collapse into one.
const MIN_CHECK_INTERVAL_MS = 2000;

type CompletionMessage = { type: typeof MESSAGE_TYPE };

// The failed authorization of a vMCP component's preconfigured OAuth, as the callback reports it to
// the completion page (pkg/api/handlers/mcpgateway/oauth, preconfiguredOAuthCallback). code is one of
// a fixed set of reasons, which the waiting page words itself: anyone can craft a link to the
// completion page, so neither it nor the waiting page shows any text that came from its URL.
export type OAuthFailure = { vmcpID: string; componentID: string; code: string };

type FailureMessage = { type: typeof FAILURE_TYPE } & OAuthFailure;

function isFailureMessage(data: unknown): data is FailureMessage {
	if (typeof data !== 'object' || data === null) return false;
	const message = data as Partial<FailureMessage>;
	return (
		message.type === FAILURE_TYPE &&
		typeof message.vmcpID === 'string' &&
		typeof message.componentID === 'string' &&
		typeof message.code === 'string'
	);
}

function isCompletionMessage(data: unknown): data is CompletionMessage {
	return (
		typeof data === 'object' && data !== null && (data as { type?: unknown }).type === MESSAGE_TYPE
	);
}

// Authenticate links open without an opener, so the callback tab reaches the
// waiting page over a same-origin channel instead of window.opener. The message
// is only a hint to ask the server again; it carries no authentication data.
export function announceOAuthCompletion() {
	if (typeof BroadcastChannel === 'undefined') return;
	const channel = new BroadcastChannel(CHANNEL_NAME);
	channel.postMessage({ type: MESSAGE_TYPE } satisfies CompletionMessage);
	channel.close();
}

export function onOAuthCompletion(
	callback: () => void,
	minIntervalMs = MIN_CHECK_INTERVAL_MS
): () => void {
	if (typeof BroadcastChannel === 'undefined') return () => {};

	// Monotonic, so a wall-clock correction cannot stretch the window and stall later checks.
	let lastRun = -Infinity;
	let trailing: ReturnType<typeof setTimeout> | undefined;

	const run = () => {
		clearTimeout(trailing);
		trailing = undefined;
		lastRun = performance.now();
		callback();
	};

	const channel = new BroadcastChannel(CHANNEL_NAME);
	channel.onmessage = (event: MessageEvent) => {
		if (!isCompletionMessage(event.data)) return;
		const wait = lastRun + minIntervalMs - performance.now();
		if (wait <= 0) {
			run();
		} else if (!trailing) {
			// A completion inside the window still gets its own check once the window closes.
			trailing = setTimeout(run, wait);
		}
	};

	return () => {
		clearTimeout(trailing);
		channel.close();
	};
}

// Tells the page waiting for the authorization of a vMCP component's preconfigured OAuth that it
// failed, so that it stops waiting: a failed callback leaves the state it reads unchanged.
export function announceOAuthFailure(failure: OAuthFailure) {
	if (typeof BroadcastChannel === 'undefined') return;
	const channel = new BroadcastChannel(CHANNEL_NAME);
	channel.postMessage({ type: FAILURE_TYPE, ...failure } satisfies FailureMessage);
	channel.close();
}

// Calls callback with each failure announced. The listener decides whether the failure is of the
// authorization it waits for.
export function onOAuthFailure(callback: (failure: OAuthFailure) => void): () => void {
	if (typeof BroadcastChannel === 'undefined') return () => {};
	const channel = new BroadcastChannel(CHANNEL_NAME);
	channel.onmessage = (event: MessageEvent) => {
		if (!isFailureMessage(event.data)) return;
		const { vmcpID, componentID, code } = event.data;
		callback({ vmcpID, componentID, code });
	};
	return () => channel.close();
}
