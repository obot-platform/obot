import { test, expect, type Locator } from '@playwright/test';
import { readFileSync } from 'node:fs';
import versions from '../versions.json';

const olderVersionPrefixes = versions.slice(1).map(version => `/${version}`);

test('analytics follow the published CookieYes rules and stop in both tabs after withdrawal', async ({ page, context }) => {
  const analyticsRequests: string[] = [];
  await context.route(
    /^https:\/\/www\.(clarity\.ms\/tag\/|googletagmanager\.com\/gtag\/js)/,
    async route => {
      analyticsRequests.push(route.request().url());
      await route.fulfill({ contentType: 'application/javascript', body: '' });
    },
  );
  await context.route('https://cdn-cookieyes.com/client_data/*/script.js', route => route.fulfill({
    contentType: 'application/javascript',
    body: `
      const mode = location.search.slice(1);
      const savedConsent = () => document.cookie.match(/(?:^|; )cookieyes-consent=([^;]+)/)?.[1];
      window.getCkyConsent = () => ({
        isUserActionCompleted: savedConsent() !== undefined,
        categories: {
          analytics: savedConsent() === 'accepted' ||
            (savedConsent() === undefined && mode !== ''),
        },
      });
      document.addEventListener('DOMContentLoaded', () => {
        const prompt = document.createElement('dialog');
        prompt.setAttribute('aria-label', 'Cookie preferences');
        prompt.innerHTML = '<button>Accept analytics</button><button>Reject analytics</button>';
        document.body.appendChild(prompt);
        prompt.addEventListener('click', event => {
          if (event.target.tagName !== 'BUTTON') return;
          const accepted = event.target.textContent === 'Accept analytics';
          document.cookie = 'cookieyes-consent=' + (accepted ? 'accepted' : 'rejected') + '; Path=/';
          prompt.close();
          document.dispatchEvent(new CustomEvent('cookieyes_consent_update', {
            detail: { accepted: accepted ? ['analytics'] : [], rejected: accepted ? [] : ['analytics'] },
          }));
        });
        document.addEventListener('click', event => {
          if (event.target.closest('.cky-banner-element')) prompt.showModal();
        });
        if (savedConsent() === undefined && mode === '') prompt.showModal();
        if (mode !== 'pending') {
          document.dispatchEvent(new CustomEvent('cookieyes_banner_load', { detail: getCkyConsent() }));
        }
      });
    `,
  }));

  await page.goto('/?pending');
  expect(await page.evaluate(() => typeof window.obotDocsAnalyticsDataLayer)).toBe('undefined');
  expect(analyticsRequests).toHaveLength(0);
  for (const mode of ['opt-out', 'no-banner']) {
    await page.goto(`/?${mode}`);
    await expect.poll(() => analyticsRequests.length).toBe(2);
    analyticsRequests.length = 0;
  }

  await page.goto('/');
  const settings = page.getByRole('contentinfo').getByRole('button', { name: 'Cookie settings' });
  const preferences = page.getByRole('dialog', { name: 'Cookie preferences' });
  await expect(preferences).toBeVisible();
  expect(analyticsRequests).toHaveLength(0);

  await preferences.getByRole('button', { name: 'Reject analytics' }).click();
  await expect(preferences).toBeHidden();
  await page.reload();
  await settings.click();
  await expect(preferences).toBeVisible();
  expect(analyticsRequests).toHaveLength(0);

  await preferences.getByRole('button', { name: 'Accept analytics' }).click();
  await expect.poll(() => analyticsRequests).toEqual(expect.arrayContaining([
    expect.stringContaining('clarity.ms/tag/'),
    expect.stringContaining('googletagmanager.com/gtag/js'),
  ]));
  expect(analyticsRequests).toHaveLength(2);

  const secondTab = await context.newPage();
  await secondTab.goto('/next/');
  await expect.poll(() => analyticsRequests.length).toBe(4);
  await expect(secondTab.getByRole('dialog', { name: 'Cookie preferences' })).toBeHidden();

  await settings.click();
  await Promise.all([
    page.waitForEvent('load'),
    secondTab.waitForEvent('load'),
    preferences.getByRole('button', { name: 'Reject analytics' }).click(),
  ]);
  for (const tab of [page, secondTab]) {
    await tab.getByRole('contentinfo').getByRole('button', { name: 'Cookie settings' }).click();
    await expect(tab.getByRole('dialog', { name: 'Cookie preferences' })).toBeVisible();
    expect(await tab.evaluate(() => [typeof window.obotDocsAnalyticsDataLayer, typeof window.clarity])).toEqual([
      'undefined',
      'undefined',
    ]);
  }
  expect(analyticsRequests).toHaveLength(4);
});

test('current documentation navigation and direct loads', async ({ page }) => {
  test.setTimeout(240_000);
  await page.goto('/next/');
  await expect(page.locator('article').first()).toBeVisible();
  const discovered = new Set<string>();
  async function visit(item: Locator) {
    const toggle = item.locator(':scope > .menu__list-item-collapsible > button, :scope > .menu__list-item-collapsible > a[role=button]');
    if (await toggle.count() && (await item.getAttribute('class'))?.includes('menu__list-item--collapsed')) await toggle.click();
    for (const href of await item.locator('a[href]').evaluateAll(elements => elements.map(el => el.getAttribute('href')!))) {
      if (href !== '#') discovered.add(href);
    }
    const children = item.locator(':scope > ul > li');
    for (let i = 0; i < await children.count(); i++) await visit(children.nth(i));
  }
  const categories = page.locator('.theme-doc-sidebar-menu > li');
  await expect(page.locator('.theme-doc-sidebar-menu > li > .menu__list-item-collapsible > a')).toHaveText([
    'Start Here', 'MCP Gateway', 'LLM Gateway',
    'Registries & Skills', 'Device Management (Sentry)', 'Claude Environments (experimental)', 'Security & Governance', 'Deploy & Operate', 'Architecture', 'Reference',
  ]);
  for (let i = 0; i < await categories.count(); i++) await visit(categories.nth(i));
  // Nested groups are deliberate. Add one here only as an intended navigation
  // change; other references stay in page content rather than catch-all groups.
  await expect(page.locator('.theme-doc-sidebar-menu > li > ul .menu__list-item-collapsible > a')).toHaveText([
    'MCP server configuration', 'Cloud deployments',
  ]);
  const links = [...discovered];
  expect(links.length).toBeGreaterThan(0);
  for (const href of links) {
    expect(href).toMatch(/^\/next\//);
    const response = await page.goto(href);
    expect(response?.status(), href).toBe(200);
    await expect(page.locator('article').first(), href).toBeVisible();
  }
  await page.goto('/next/');
  const link = page.locator('.theme-doc-sidebar-menu a[href]').filter({ hasText: 'Server configuration' }).first();
  if (await link.count()) {
    // Exercise React navigation as well as direct HTTP requests.
    await link.evaluate((el: HTMLElement) => el.click());
    await expect(page).toHaveURL(/server-configuration/);
    await expect(page.locator('article').first()).toBeVisible();
    await page.reload();
    await expect(page.locator('article').first()).toBeVisible();
  }
});

test('Cloudflare redirects consolidated guides within their documentation version', async ({ page, request }) => {
  const rules = readFileSync(`${__dirname}/../static/_redirects`, 'utf8')
    .split('\n')
    .map(line => line.trim())
    .filter(line => line && !line.startsWith('#'))
    .map(line => line.split(/\s+/));
  const destinations = new Set<string>();
  expect(rules.length).toBeGreaterThan(0);
  for (const [source, destination, status] of rules) {
    expect(status, source).toBe('302');
    const response = await request.get(source, { maxRedirects: 0 });
    expect(response.status(), source).toBe(Number(status));
    expect(response.headers().location, source).toBe(destination);
    destinations.add(destination);
    if (source.endsWith('/')) {
      // Redirects must not leave empty documentation pages in the Markdown corpus.
      const markdown = `${source.slice(0, -1)}.md`;
      expect((await request.get(markdown, { maxRedirects: 0 })).status(), markdown).toBe(404);
      if (!source.startsWith('/next/') && !olderVersionPrefixes.some(prefix => source.startsWith(`${prefix}/`))) {
        const pinned = `/${versions[0]}${markdown}`;
        expect((await request.get(pinned, { maxRedirects: 0 })).status(), pinned).toBe(404);
      }
    }
  }
  for (const destination of destinations) {
    const response = await request.get(destination, { maxRedirects: 0 });
    expect(response.status(), destination).toBe(200);
    expect(await response.text(), destination).toContain('<article');
  }
  for (const prefix of ['', '/next', ...olderVersionPrefixes]) {
    const source = `${prefix}/functionality/mcp-servers/`;
    const response = await request.get(source, { maxRedirects: 0 });
    expect(response.status(), source).toBe(200);
    expect(await response.text(), source).toContain('single-user-server');
  }
  // Pre-refactor releases still have real guides at these paths. Do not send
  // their readers into another version or a replacement that does not exist.
  for (const version of ['v0.26.0', 'v0.25.0'].filter(version => versions.includes(version))) {
    for (const source of ['/configuration/user-roles/', '/functionality/skills/']) {
      const response = await request.get(`/${version}${source}`, { maxRedirects: 0 });
      expect(response.status(), `${version}${source}`).toBe(200);
    }
  }
  // Exact old fragments are deliberately not translated. The page itself
  // redirects successfully even when the old section moved to another guide.
  await page.goto('/next/functionality/virtual-mcps/#tools-and-profiles');
  expect(new URL(page.url()).pathname).toBe('/next/mcp-gateway/server-types/');
  expect(new URL(page.url()).hash).toBe('#tools-and-profiles');
  await expect(page.locator('article').first()).toBeVisible();
  for (const prefix of ['', '/next']) {
    await page.goto(`${prefix}/configuration/mcp-server-oauth-configuration/#old-heading`);
    expect(new URL(page.url()).pathname).toBe(`${prefix}/mcp-gateway/server-configuration/`);
    expect(new URL(page.url()).hash).toBe('#static-oauth');
    await expect(page.locator('#static-oauth')).toBeVisible();
    await expect(page.locator('#credential-status-and-rotation')).toBeVisible();
  }
  // v0.27 has no shared server-configuration guide, so keep its OAuth reference.
  if (versions.includes('v0.27.0')) {
    const previousOAuth = await request.get('/v0.27.0/configuration/mcp-server-oauth-configuration/', { maxRedirects: 0 });
    expect(previousOAuth.status()).toBe(200);
  }
});

test('retained legacy MCP server sections still link to relocated procedures', async ({ page }) => {
  for (const [source, anchor, target] of [
    ['functionality/mcp-servers', 'npx-nodetypescript-based-mcp-servers', 'concepts/mcp-hosting'],
  ]) {
    await page.goto(`/next/${source}/#${anchor}`);
    const heading = page.locator(`[id="${anchor}"]`);
    await expect(heading).toBeVisible();
    await expect(page.locator('.theme-doc-sidebar-menu')).toBeVisible();
    await heading.locator('xpath=following-sibling::p[1]/a').click();
    expect(new URL(page.url()).pathname).toBe(`/next/${target}/`);
    const fragment = decodeURIComponent(new URL(page.url()).hash.slice(1));
    expect(fragment).not.toBe('');
    await expect(page.locator(`[id="${fragment}"]`)).toBeVisible();
  }
});

test('released versions remain available', async ({ page }) => {
  const routes = ['/', ...olderVersionPrefixes.map(prefix => `${prefix}/`)];
  for (const route of routes) {
    const response = await page.goto(route);
    expect(response?.status()).toBe(200);
    await expect(page.locator('article').first()).toBeVisible();
    expect(new URL(page.url()).pathname).toBe(route);
  }
  await page.goto('/next/');
  await page.locator('.navbar .dropdown').first().hover();
  await page.locator('.navbar .dropdown__menu a').filter({ hasText: versions[0] }).click();
  await expect(page).toHaveURL(/\/$/);
  expect(new URL(page.url()).pathname).toBe('/');
});

test('category titles navigate and separate controls expand without navigating', async ({ page }) => {
  const destinations = [
    ['Start Here', '/next/start-here/connect/'],
    ['Architecture', '/next/concepts/architecture/'],
    ['MCP Gateway', '/next/concepts/mcp-gateway/'],
    ['LLM Gateway', '/next/llm-gateway/how-it-works/'],
    ['Registries & Skills', '/next/registries/overview/'],
    ['Device Management (Sentry)', '/next/device-management/how-sentry-works/'],
    ['Claude Environments (experimental)', '/next/claude-environments/overview/'],
    ['Security & Governance', '/next/security/model/'],
    ['Deploy & Operate', '/next/installation/overview/'],
    ['Reference', '/next/reference/'],
  ];
  for (const [label, route] of destinations) {
    await page.goto('/next/start-here/choose/');
    const category = page.locator('.theme-doc-sidebar-menu > li').filter({
      has: page.getByRole('link', { name: label, exact: true }),
    });
    await category.locator(':scope > .menu__list-item-collapsible > button').click();
    expect(new URL(page.url()).pathname).toBe('/next/start-here/choose/');
    const title = category.locator(':scope > .menu__list-item-collapsible > a');
    await expect(title).toHaveAttribute('href', route);
    await title.click();
    expect(new URL(page.url()).pathname).toBe(route);
    await expect(page.locator('article').first()).toBeVisible();
  }
});

test('Markdown links follow in-app navigation and documentation versions', async ({ page, request }) => {
  await page.goto('/');
  const markdown = page.getByRole('link', { name: 'View as Markdown', exact: true });
  await expect(markdown).toHaveAttribute('href', `/${versions[0]}/index.md`);
  // Click a real React navigation link rather than issuing another page.goto.
  await page.locator('article a[href="/installation/docker-deployment/"]').first().click();
  await expect(page).toHaveURL(/\/installation\/docker-deployment\/$/);
  await expect(markdown).toHaveAttribute('href', `/${versions[0]}/installation/docker-deployment.md`);
  await expect(page.locator('head link[rel="alternate"][type="text/markdown"]')).toHaveAttribute('href', new RegExp(`/${versions[0]}/installation/docker-deployment.md$`));
  for (const [html, expected] of [['/next/', '/next/index.md'], [`/${versions[1]}/`, `/${versions[1]}/index.md`]]) {
    await page.goto(html);
    await expect(markdown).toHaveAttribute('href', expected);
  }
  for (const url of ['/index.md', `/${versions[0]}/index.md`, '/next/index.md', `/${versions[1]}/installation/docker-deployment.md`]) {
    const response = await request.get(url);
    expect(response.status()).toBe(200);
    expect(response.headers()['content-type']).toContain('text/markdown');
    expect(response.headers()['x-robots-tag']).toBe('noindex');
    expect(await response.text()).toMatch(/^---\ntitle:/);
  }
  const alias = await request.get('/index.md');
  const pinned = await request.get(`/${versions[0]}/index.md`);
  expect(await alias.text()).toBe(await pinned.text());
  const full = await request.get(`/${versions[0]}/llms-full.txt`);
  expect(full.status()).toBe(200);
  expect(full.headers()['content-type']).toContain('text/plain');
  expect(full.headers()['x-robots-tag']).toBe('noindex');
  const rootFull = await request.get('/llms-full.txt');
  expect(rootFull.status()).toBe(200);
  expect(rootFull.headers()['content-type']).toContain('text/plain');
  expect(rootFull.headers()['x-robots-tag']).toBe('noindex');
  expect(await rootFull.text()).toBe(await full.text());
  const root = await request.get('/llms.txt');
  expect(root.status()).toBe(200);
  expect(root.headers()['x-robots-tag']).toBeUndefined();
  const old = await request.get(`/${versions[1]}/llms.txt`);
  expect(old.headers()['x-robots-tag']).toBe('noindex');
  const missing = await request.get('/no-such-agent-doc.md');
  expect(missing.status()).toBe(404);
  // The 404 body is the HTML not-found page, so it must not be labeled as Markdown.
  expect(missing.headers()['content-type']).toContain('text/html');
});

test('Markdown discovery is present in raw server-rendered HTML', async ({ page, request }) => {
  for (const [route, markdown] of [
    ['/', `/${versions[0]}/index.md`],
    ['/next/', '/next/index.md'],
    [`/${versions[1]}/`, `/${versions[1]}/index.md`],
  ]) {
    const response = await request.get(route);
    expect(response.status()).toBe(200);
    // DOMParser parses the HTTP body without executing scripts or hydration.
    const links = await page.evaluate(html => {
      const doc = new DOMParser().parseFromString(html, 'text/html');
      return {
        alternate: doc.querySelector('head link[rel="alternate"][type="text/markdown"]')?.getAttribute('href'),
        visible: Array.from(doc.querySelectorAll('a')).find(a => a.textContent === 'View as Markdown')?.getAttribute('href'),
      };
    }, await response.text());
    expect(new URL(links.alternate!).pathname).toBe(markdown);
    expect(links.visible).toBe(markdown);
    expect((await request.get(markdown)).status()).toBe(200);
  }
});
