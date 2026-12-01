import DOMPurify from 'dompurify';
import { micromark } from 'micromark';
import { gfm, gfmHtml } from 'micromark-extension-gfm';

export function toHTMLFromMarkdown(
	markdown: string,
	enableVideoAndIframeProcessing = false
): string {
	const html = micromark(markdown, {
		extensions: [gfm()],
		htmlExtensions: [gfmHtml()],
		allowDangerousHtml: typeof window !== 'undefined' ? enableVideoAndIframeProcessing : false
	});

	if (typeof window !== 'undefined') {
		// DOMPurify requires browser, errors in SSR
		const sanitized = DOMPurify.sanitize(html);

		const processedHtml = enableVideoAndIframeProcessing
			? processVideoAndIframeTags(sanitized)
			: sanitized;
		return processedHtml;
	}

	return html;
}

const ALLOWED_PROTOCOLS = ['https:'] as const;

function isAllowedSrc(url: string): boolean {
	try {
		const parsed = new URL(url, document.baseURI);
		return ALLOWED_PROTOCOLS.includes(parsed.protocol as (typeof ALLOWED_PROTOCOLS)[number]);
	} catch {
		return false;
	}
}

const MEDIA_TAG_REGEX = /<(iframe|video)(\s[^<>]*)><\/\1>/g;
const SRC_ATTR_REGEX = /\ssrc="([^"]*)"/;

function iframeSandbox(src: string): string {
	// allow-scripts: Embedded video players (YouTube, Vimeo, etc.) need scripts and their
	// own origin's storage to play
	// allow-presentation: Casting or presenting is still allowed.
	const tokens = ['allow-scripts', 'allow-presentation'];
	if (new URL(src, document.baseURI).origin !== window.location.origin) {
		// allow-same-origin: Players need it for their own cookies and storage.
		// But we don't want the sandbox to be removable via same-origin script
		// so only pass this when the src is not same-origin.
		tokens.push('allow-same-origin');
	}
	return tokens.join(' ');
}

function createMediaElement(tag: 'iframe' | 'video', src: string): HTMLElement {
	if (tag === 'iframe') {
		const iframe = document.createElement('iframe');
		iframe.src = src;
		iframe.setAttribute('sandbox', iframeSandbox(src));
		iframe.setAttribute('frameborder', '0');
		iframe.setAttribute('allowfullscreen', 'true');
		return iframe;
	}
	const video = document.createElement('video');
	video.src = src;
	video.setAttribute('controls', 'true');
	return video;
}

const processVideoAndIframeTags = (html: string): string => {
	const tempDiv = document.createElement('div');
	tempDiv.innerHTML = html;

	const walker = document.createTreeWalker(tempDiv, NodeFilter.SHOW_TEXT, {
		acceptNode: (node) => {
			const text = node.textContent || '';
			return text.includes('<iframe') || text.includes('<video')
				? NodeFilter.FILTER_ACCEPT
				: NodeFilter.FILTER_REJECT;
		}
	});

	const textNodesToProcess: Text[] = [];
	let node;
	while ((node = walker.nextNode()) !== null) {
		textNodesToProcess.push(node as Text);
	}

	textNodesToProcess.forEach((textNode) => {
		const text = textNode.textContent || '';
		const fragment = document.createDocumentFragment();
		let lastIndex = 0;
		let changed = false;

		for (const match of text.matchAll(MEDIA_TAG_REGEX)) {
			const [fullMatch, tag, attrs] = match;
			const src = SRC_ATTR_REGEX.exec(attrs)?.[1];
			if (src === undefined) continue;
			const index = match.index ?? 0;

			if (index > lastIndex) {
				fragment.appendChild(document.createTextNode(text.slice(lastIndex, index)));
			}
			if (isAllowedSrc(src)) {
				fragment.appendChild(createMediaElement(tag as 'iframe' | 'video', src));
			}
			lastIndex = index + fullMatch.length;
			changed = true;
		}

		if (!changed) return;
		if (lastIndex < text.length) {
			fragment.appendChild(document.createTextNode(text.slice(lastIndex)));
		}
		textNode.replaceWith(fragment);
	});

	return tempDiv.innerHTML;
};

const updateLinksWithTargetBlank = (html: string) => {
	return html.replace(/<a href=/g, '<a target="_blank" rel="noopener noreferrer" href=');
};

export function toHTMLFromMarkdownWithNewTabLinks(
	markdown: string,
	enableVideoAndIframeProcessing = false
): string {
	return updateLinksWithTargetBlank(toHTMLFromMarkdown(markdown, enableVideoAndIframeProcessing));
}

const INLINE_MARKDOWN_TAGS = ['a', 'br', 'code', 'del', 'em', 'strong'];
const INLINE_MARKDOWN_ATTRIBUTES = ['href', 'title'];

/** Render short, inline-only Markdown without allowing media or block-level markup. */
export function toInlineHTMLFromMarkdown(markdown: string): string {
	const html = micromark(markdown, {
		extensions: [gfm()],
		htmlExtensions: [gfmHtml()]
	});
	// Remove generated image tags before any DOM parser sees their src attributes.
	const htmlWithoutImages = html.replace(/<img\b[^>]*>/gi, '');

	if (typeof window === 'undefined') {
		// micromark escapes raw HTML by default. Remove the block and media tags it generates,
		// leaving only the inline formatting allowed by this preview renderer.
		return updateLinksWithTargetBlank(
			htmlWithoutImages.replace(/<\/?(?!a\b|br\b|code\b|del\b|em\b|strong\b)[a-z][^>]*>/gi, '')
		);
	}

	return updateLinksWithTargetBlank(
		DOMPurify.sanitize(htmlWithoutImages, {
			ALLOWED_TAGS: INLINE_MARKDOWN_TAGS,
			ALLOWED_ATTR: INLINE_MARKDOWN_ATTRIBUTES
		})
	);
}

export function stripMarkdownToText(markdown: string): string {
	// First convert markdown to HTML
	const html = toHTMLFromMarkdown(markdown);

	// Create a temporary DOM element to parse the HTML
	const tempDiv = typeof document !== 'undefined' ? document.createElement('div') : null;

	if (tempDiv) {
		// Set the HTML content
		tempDiv.innerHTML = html;

		// Get the text content, which automatically strips all HTML tags
		const text = (tempDiv.textContent || tempDiv.innerText || '')
			.replace(/\s+/g, ' ') // Clean up extra whitespace
			.trim();

		return text;
	} else {
		// Fallback for SSR: use regex to strip HTML tags
		const text = html
			.replace(/<[^>]*>/g, '') // Remove all HTML tags
			.replace(/&nbsp;/g, ' ') // Replace &nbsp; with space
			.replace(/&amp;/g, '&') // Replace &amp; with &
			.replace(/&lt;/g, '<') // Replace &lt; with <
			.replace(/&gt;/g, '>') // Replace &gt; with >
			.replace(/&quot;/g, '"') // Replace &quot; with "
			.replace(/&#39;/g, "'") // Replace &#39; with '
			.replace(/\s+/g, ' ') // Replace multiple whitespace with single space
			.trim();

		return text;
	}
}

export function splitFrontmatter(markdown: string): { frontmatter: string; body: string } {
	const trimmed = markdown.trimStart();
	if (!trimmed.startsWith('---')) {
		return { frontmatter: '', body: markdown };
	}
	const afterFirstFence = trimmed.slice(3);
	const secondFenceIndex = afterFirstFence.indexOf('\n---');
	if (secondFenceIndex === -1) {
		return { frontmatter: '', body: markdown };
	}
	const fenceEnd = afterFirstFence.indexOf('\n---') + 4; // include \n---
	const frontmatter = markdown.slice(0, markdown.length - trimmed.length + 3 + fenceEnd);
	const body = markdown.slice(markdown.length - trimmed.length + 3 + fenceEnd).replace(/^\n?/, '');
	return { frontmatter, body };
}
