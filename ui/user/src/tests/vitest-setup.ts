import '../app.css';
import { useFastAnimations } from './helpers/fastAnimations';
import { useShortTimeouts } from './helpers/shortTimeouts';
import { worker } from './mocks/worker';
import './test.css';
import 'devicon/devicon.min.css';
import { beforeAll, beforeEach, afterEach, afterAll } from 'vitest';
import { cleanup } from 'vitest-browser-svelte/pure';
import { locators } from 'vitest/browser';

locators.extend({
	getByCSS(selector) {
		return `css=${selector}`;
	}
});

let restoreTimeouts: (() => void) | undefined;
let restoreAnimations: (() => void) | undefined;

beforeAll(async () => {
	restoreTimeouts = useShortTimeouts();
	restoreAnimations = useFastAnimations();
	await worker.start({
		quiet: true,
		onUnhandledRequest(request, print) {
			// Static files are served by the app. Let them through instead of failing the handler.
			if (
				/\.(?:svg|png|jpe?g|gif|webp|ico|woff2?|ttf|otf|eot)$/i.test(new URL(request.url).pathname)
			)
				return;
			print.error();
			throw new Error(`Unhandled ${request.method} ${new URL(request.url).pathname}`);
		}
	});
});

function clearStorage() {
	localStorage.clear();
	sessionStorage.clear();
}

beforeEach(clearStorage);

afterEach(async () => {
	clearStorage();
	await worker.resetHandlers();
});

afterAll(async () => {
	cleanup();
	restoreAnimations?.();
	restoreTimeouts?.();
	await worker.stop();
	// Chromium collects removed test iframes lazily and can exhaust CI memory first.
	(globalThis as { gc?: () => void }).gc?.();
});
