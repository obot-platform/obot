import { themes as prismThemes } from "prism-react-renderer";
import type { Config } from "@docusaurus/types";
import type * as Preset from "@docusaurus/preset-classic";
import versions from "./versions.json";
import { readFileSync } from "node:fs";
import path from "node:path";

// This runs in Node.js - Don't use client-side code here (browser APIs, JSX...)

// First version in versions.json is the latest, rest are older versions
// If versions.json is empty, fall back to the "current" version label.
const latestVersion = versions[0] ?? "current";
// olderVersions may legitimately be empty (when there is only one or zero versions).
// This is safe: the subsequent .map calls will just operate on an empty array.
const olderVersions = versions.slice(1);

// Generate static-host browser fallbacks from the same rules Cloudflare uses.
// One trailing-slash spelling is enough for each generated HTML redirect.
const consolidatedGuideRedirects = readFileSync(
  path.join(__dirname, "static/_redirects"),
  "utf8",
)
  .split(/\r?\n/)
  .filter((line) => line.startsWith("/") && line.split(/\s+/)[0].endsWith("/"))
  .map((line) => {
    const [from, to] = line.split(/\s+/);
    return { from, to };
  });

// Generate version config for older versions (latest is served at root)
// "unmaintained" banner shows a warning that this is an older version with link to latest
// noIndex prevents search engines from indexing older version pages (rendered via React Helmet)
const versionsConfig = Object.fromEntries(
  olderVersions.map((version) => [
    version,
    {
      label: version,
      banner: "unmaintained" as const,
      path: version,
      noIndex: true,
    },
  ]),
);

// Generate sitemap ignore patterns for older and unreleased versions
const sitemapIgnorePatterns = [
  ...olderVersions.map((version) => `/${version}/**`),
  "/next/**",
];

const config: Config = {
  title: "Obot Docs",
  tagline: "",
  favicon: "img/favicon.ico",
  url: process.env.DOCS_SITE_URL || "https://docs.obot.ai",
  baseUrl: "/",
  trailingSlash: true,
  organizationName: "obot-platform",
  projectName: "obot",
  onBrokenLinks: "throw",
  onBrokenAnchors: "throw",

  headTags: process.env.DOCS_DISABLE_ANALYTICS === "1" ? [] : [
    {
      tagName: "script",
      attributes: { type: "text/plain", "data-category": "analytics" },
      innerHTML: `
        (function(c,l,a,r,i,t,y){
            c[a]=c[a]||function(){(c[a].q=c[a].q||[]).push(arguments)};
            t=l.createElement(r);t.async=1;t.src="https://www.clarity.ms/tag/"+i;
            y=l.getElementsByTagName(r)[0];y.parentNode.insertBefore(t,y);
        })(window, document, "clarity", "script", "zluuu6dgg6");
        window.clarity("consentv2", { analytics_Storage: "granted", ad_Storage: "denied" });
      `,
    },
    {
      tagName: "script",
      attributes: { type: "text/plain", "data-category": "analytics" },
      innerHTML: `
        window.dataLayer = window.dataLayer || [];
        window.gtag = function() { window.dataLayer.push(arguments); };
        window.gtag("consent", "default", {
          analytics_storage: "granted",
          ad_storage: "denied",
          ad_user_data: "denied",
          ad_personalization: "denied"
        });
        window.gtag("js", new Date());
        window.gtag("config", "G-PEVETR00V7", { cookie_domain: location.hostname });
      `,
    },
    {
      tagName: "script",
      attributes: {
        type: "text/plain",
        "data-category": "analytics",
        "data-src": "https://www.googletagmanager.com/gtag/js?id=G-PEVETR00V7",
        async: true,
      },
    },
    {
      tagName: "script",
      attributes: { type: "text/plain", "data-category": "!analytics" },
      innerHTML: `
        window.clarity?.("consentv2", { analytics_Storage: "denied", ad_Storage: "denied" });
        window.gtag?.("consent", "update", { analytics_storage: "denied" });
      `,
    },
  ],

  i18n: {
    defaultLocale: "en",
    locales: ["en"],
  },

  markdown: {
    mermaid: true,
    hooks: { onBrokenMarkdownLinks: "throw" },
  },

  themes: ["@docusaurus/theme-mermaid"],

  plugins: [
    "./plugins/agent-docs/index.mjs",
    // Custom plugin to rewrite canonical URLs in versioned docs to point to latest
    "./plugins/canonical-urls.ts",
    // Custom plugin to inject JSON-LD structured data into built HTML pages
    "./plugins/structured-data.ts",
    [
      "@docusaurus/plugin-client-redirects",
      {
        redirects: [
          ...consolidatedGuideRedirects,
          {
            from: "/next/agents/availability",
            to: "/next/start-here/choose",
          },
          {
            from: "/next/agents/first-agent",
            to: "/next/start-here/govern",
          },
          {
            from: "/next/agents/identity",
            to: "/next/security/credentials",
          },
          {
            from: "/next/agents/runtime",
            to: "/next/installation/overview",
          },
          {
            from: "/next/agents/workflows",
            to: "/next/registries/publish-skills",
          },
          {
            from: "/next/concepts/obot-agent",
            to: "/next/start-here/choose",
          },
          {
            from: "/next/functionality/obot-agent-management",
            to: "/next/security/model",
          },
          {
            from: "/next/functionality/workflow-sharing",
            to: "/next/registries/publish-skills",
          },
          {
            from: "/functionality/mcp-registries",
            to: "/mcp-gateway/access/",
          },
          {
            from: "/concepts/admin/mcp-server-catalogs",
            to: "/configuration/mcp-server-gitops",
          },
          {
            from: "/concepts/mcp-gateway/overview",
            to: "/concepts/mcp-gateway",
          },
          {
            from: "/installation/general",
            to: "/installation/overview",
          },
          {
            from: "/tutorials/knowledge-assistant",
            to: "/",
          },
          {
            from: "/configuration/workspace-provider",
            to: "/start-here/choose",
          },
          {
            from: "/functionality/chat/overview",
            to: "/start-here/choose",
          },
          {
            from: "/concepts/obot-agent",
            to: "/start-here/choose",
          },
          {
            from: "/functionality/obot-agent-management",
            to: "/security/model",
          },
          {
            from: "/functionality/workflow-sharing",
            to: "/registries/publish-skills",
          },
          {
            from: "/functionality/mcp-inspector",
            to: "/mcp-gateway/inspector",
          },
        ],
        createRedirects(existingPath: string) {
          if (existingPath.endsWith("/functionality/agent-auth-scopes/")) {
            return existingPath.replace(
              "/functionality/agent-auth-scopes/",
              "/functionality/api-keys/",
            );
          }
          if (existingPath.endsWith("/functionality/ai-judge-policies/")) {
            return existingPath.replace(
              "/functionality/ai-judge-policies/",
              "/functionality/message-policies/",
            );
          }
          return undefined;
        },
      },
    ],
  ],

  presets: [
    [
      "classic",
      {
        docs: {
          sidebarPath: "./sidebars.ts",
          editUrl: "https://github.com/obot-platform/obot/tree/main/docs",
          routeBasePath: "/", // Serve the docs at the site's root

          // Versioning configuration - dynamically generated from versions.json
          lastVersion: latestVersion,
          versions: {
            // The "current" version (served at /next/) is unreleased and should not be indexed
            current: {
              noIndex: true,
            },
            ...versionsConfig,
          },
        },
        theme: {
          customCss: "./src/css/custom.css",
        },
        blog: false,
        sitemap: {
          // Exclude older versioned and unreleased (/next/) docs from sitemap
          // Only the latest version should be indexed
          ignorePatterns: sitemapIgnorePatterns,
        },
      } satisfies Preset.Options,
    ],
  ],

  themeConfig: {
    // Replace with your project's social card
    image: "img/obot-logo-blue-black-text.svg",
    navbar: {
      logo: {
        alt: "Obot Logo",
        src: "img/obot-logo-blue-black-text.svg",
        srcDark: "img/obot-logo-blue-white-text.svg",
      },
      items: [
        {
          type: "docsVersionDropdown",
          position: "left",
          dropdownActiveClassDisabled: true,
        },
        {
          href: "https://github.com/obot-platform/obot",
          label: "GitHub",
          position: "right",
        },
        {
          href: "https://discord.gg/9sSf4UyAMC",
          label: "Discord",
          position: "right",
        },
      ],
    },
    footer: {
      // "light" lets the theme decide the footer color per color mode; "dark"
      // forces Infima's slate background in both modes. See src/css/custom.css.
      style: "light",
      links: [
        { html: '<a href="/llms.txt">Documentation for AI agents</a>' },
        {
          html: '<button type="button" class="button button--link" data-cc="show-preferencesModal">Cookie settings</button>',
        },
        {
          label: "GitHub",
          to: "https://github.com/obot-platform/obot",
        },
        {
          label: "Discord",
          to: "https://discord.gg/9sSf4UyAMC",
        },
      ],
      copyright: `Copyright © ${new Date().getFullYear()} Obot AI, Inc`,
    },
    prism: {
      theme: prismThemes.github,
      darkTheme: prismThemes.vsDark,
    },
  } satisfies Preset.ThemeConfig,
};

export default config;
