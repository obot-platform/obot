import { toHTMLFromMarkdown } from './markdown';
import { afterEach, describe, expect, it } from 'vitest';

declare global {
	interface Window {
		__markdownXss?: boolean;
	}
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 50));
const parse = (html: string) => new DOMParser().parseFromString(html, 'text/html').body;

const XSS = 'window.__markdownXss=true';

async function expectNoXss(html: string) {
	const container = document.createElement('div');
	container.innerHTML = html;
	document.body.appendChild(container);
	await settle();
	container.remove();

	expect(window.__markdownXss).toBeUndefined();
	for (const el of parse(html).getElementsByTagName('*')) {
		expect(el.tagName.toLowerCase()).not.toMatch(/^(script|object|embed)$/);
		for (const attr of el.attributes) {
			expect(attr.name).not.toMatch(/^(on|srcdoc$)/i);
			expect(attr.value).not.toMatch(/^\s*(javascript|vbscript):/i);
		}
	}
}

describe('toHTMLFromMarkdown with raw HTML tags', () => {
	afterEach(() => {
		delete window.__markdownXss;
	});

	const rawPayloads = [
		{
			name: 'iframe with a javascript: src',
			markdown: `<iframe src="javascript:${XSS}"></iframe>`
		},
		{
			name: 'iframe with srcdoc',
			markdown: `<iframe srcdoc="<img src=x onerror=${XSS}>"></iframe>`
		},
		{
			name: 'iframe followed by img onerror',
			markdown: `<iframe src="x"></iframe><img src=x onerror="${XSS}">`
		},
		{
			name: 'https iframe followed by img onerror',
			markdown: `<iframe src="https://example.com/embed"></iframe><img src=x onerror="${XSS}">`
		},
		{ name: 'video with a javascript: src', markdown: `<video src="javascript:${XSS}"></video>` },
		{ name: 'video with onerror', markdown: `<video src="x" onerror="${XSS}"></video>` },
		{ name: 'img onerror', markdown: `<img src=x onerror="${XSS}">` },
		{ name: 'svg onload', markdown: `<svg onload="${XSS}"></svg>` },
		{ name: 'script tag', markdown: `<script>${XSS}</script>` },
		{ name: 'javascript: link', markdown: `<a href="javascript:${XSS}">click</a>` }
	];

	const cases = [true, false].flatMap((enabled) =>
		rawPayloads.map((payload) => ({ ...payload, enabled }))
	);

	it.each(cases)('neutralizes $name (processing: $enabled)', async ({ markdown, enabled }) => {
		const html = toHTMLFromMarkdown(markdown, enabled);

		await expectNoXss(html);
		// GFM's tag filter escapes raw <iframe> to text. Only the post-processor may turn it
		// back into an embed, and only for an https src.
		const iframes = [...parse(html).getElementsByTagName('iframe')];
		if (!enabled) {
			expect(iframes).toHaveLength(0);
		}
		for (const iframe of iframes) {
			expect(new URL(iframe.getAttribute('src') ?? '', document.baseURI).protocol).toBe('https:');
		}
	});

	it('turns a raw https iframe into an embed only when processing is enabled', () => {
		const markdown = '<iframe src="https://example.com/embed"></iframe>';

		const [iframe] = parse(toHTMLFromMarkdown(markdown, true)).getElementsByTagName('iframe');
		expect(iframe?.getAttribute('src')).toBe('https://example.com/embed');

		const disabled = parse(toHTMLFromMarkdown(markdown, false));
		expect(disabled.getElementsByTagName('iframe')).toHaveLength(0);
		expect(disabled.textContent).toContain('<iframe src="https://example.com/embed">');
	});
});

describe('toHTMLFromMarkdown with escaped iframe and video text', () => {
	afterEach(() => {
		delete window.__markdownXss;
	});

	it.each([
		{
			name: 'escaped entities',
			markdown: `&lt;iframe src="x"&gt;&lt;/iframe&gt;&lt;img src=x onerror="${XSS}"&gt;`
		},
		{
			name: 'a code span with an allowed iframe',
			markdown: `\`<iframe src="https://example.com/embed"></iframe><img src=x onerror="${XSS}">\``
		},
		{
			name: 'a code span with a javascript: iframe',
			markdown: `\`<iframe src="javascript:alert(1)"></iframe><img src=x onerror="${XSS}">\``
		}
	])('strips unsafe markup decoded from $name', async ({ markdown }) => {
		const html = toHTMLFromMarkdown(markdown, true);

		await expectNoXss(html);
		const body = parse(html);
		expect(body.getElementsByTagName('img')).toHaveLength(0);
		expect(body.textContent).toContain('<img src=x onerror=');
	});

	it('only builds the matched embed and never reparses the rest of the text', () => {
		const markdown =
			'`<iframe src="https://example.com/ok"></iframe>' +
			'<iframe src="javascript:alert(1)" style="position:fixed;inset:0"></iframe>' +
			'<iframe style="position:fixed;inset:0" src="http://example.com/x"></iframe>' +
			'<b>bold</b>`';
		const body = parse(toHTMLFromMarkdown(markdown, true));

		const iframes = [...body.getElementsByTagName('iframe')];
		expect(iframes).toHaveLength(1);
		expect(iframes[0].getAttribute('src')).toBe('https://example.com/ok');
		expect(iframes[0].hasAttribute('style')).toBe(false);
		expect(body.getElementsByTagName('b')).toHaveLength(0);
		expect(body.textContent).toContain('<b>bold</b>');
	});

	it('drops attacker-chosen attributes from an allowed https iframe', () => {
		const html = toHTMLFromMarkdown(
			'`<iframe style="position:fixed;inset:0" src="https://example.com/embed" srcdoc="x"></iframe>`',
			true
		);
		const [iframe] = parse(html).getElementsByTagName('iframe');
		expect(iframe?.getAttribute('src')).toBe('https://example.com/embed');
		expect(iframe?.hasAttribute('style')).toBe(false);
		expect(iframe?.hasAttribute('srcdoc')).toBe(false);
		expect(iframe?.hasAttribute('allowfullscreen')).toBe(true);
	});

	it('still renders an allowed https iframe', () => {
		const html = toHTMLFromMarkdown('`<iframe src="https://example.com/embed"></iframe>`', true);
		const [iframe] = parse(html).getElementsByTagName('iframe');
		expect(iframe?.getAttribute('src')).toBe('https://example.com/embed');
		expect(iframe?.hasAttribute('allowfullscreen')).toBe(true);
	});

	it('handles many unterminated media tags', () => {
		const markdown = '`' + ' <iframe src=""'.repeat(5000) + '`';
		const start = performance.now();
		const html = toHTMLFromMarkdown(markdown, true);
		expect(performance.now() - start).toBeLessThan(500);
		expect(parse(html).getElementsByTagName('iframe')).toHaveLength(0);
	});

	it('leaves a media tag without a src attribute as text', () => {
		const body = parse(toHTMLFromMarkdown('`<iframe title="x"></iframe>`', true));
		expect(body.getElementsByTagName('iframe')).toHaveLength(0);
		expect(body.textContent).toContain('<iframe title="x"></iframe>');
	});

	it('still renders an allowed https video', () => {
		const html = toHTMLFromMarkdown('`<video src="https://example.com/clip.mp4"></video>`', true);
		const [video] = parse(html).getElementsByTagName('video');
		expect(video?.getAttribute('src')).toBe('https://example.com/clip.mp4');
		expect(video?.hasAttribute('controls')).toBe(true);
	});
});
