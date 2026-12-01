import type { ClientModule } from "@docusaurus/types";

const googleAnalyticsId = "G-PEVETR00V7";
const googleAnalyticsDisabled = `ga-disable-${googleAnalyticsId}` as const;
const googleDataLayer = "obotDocsAnalyticsDataLayer";
const consentCookie = "cookieyes-consent";

type Clarity = ((...args: unknown[]) => void) & { q?: unknown[][] };

declare global {
  interface Window {
    [googleAnalyticsDisabled]?: boolean;
    [googleDataLayer]?: unknown[][];
    clarity?: Clarity;
    getCkyConsent?: () => {
      activeLaw: string;
      isUserActionCompleted: boolean;
      categories?: { analytics?: boolean };
    };
  }
}

function loadScript(src: string) {
  const script = document.createElement("script");
  script.async = true;
  script.src = src;
  document.head.appendChild(script);
}

function gtag(...args: unknown[]) {
  (window[googleDataLayer] ??= []).push(args);
}

function startClarity() {
  let clarity: Clarity | undefined;
  // CookieYes also calls Clarity on preference changes. Keep advertising
  // storage off on the docs, including after Clarity replaces its queue.
  Object.defineProperty(window, "clarity", {
    configurable: true,
    get: () => clarity,
    set: (runtime: Clarity) => {
      clarity = new Proxy(runtime, {
        apply(target, thisArg, args) {
          if (args[0] === "consentv2") {
            args[1] = { ...args[1], ad_Storage: "denied" };
          }
          return Reflect.apply(target, thisArg, args);
        },
      });
    },
  });

  const queue: Clarity = (...args) => (queue.q ??= []).push(args);
  window.clarity = queue;
  window.clarity("consentv2", { analytics_Storage: "granted", ad_Storage: "denied" });
  loadScript("https://www.clarity.ms/tag/zluuu6dgg6");
}

function startAnalytics() {
  gtag("consent", "default", {
    analytics_storage: "granted",
    ad_storage: "denied",
    ad_user_data: "denied",
    ad_personalization: "denied",
  });
  gtag("js", new Date());
  gtag("config", googleAnalyticsId, {
    cookie_domain: location.hostname,
    allow_google_signals: false,
    allow_ad_personalization_signals: false,
  });
  loadScript(`https://www.googletagmanager.com/gtag/js?id=${googleAnalyticsId}&l=${googleDataLayer}`);
  startClarity();
}

function readConsentCookie() {
  return document.cookie.split(/;\s*/).find(cookie => cookie.startsWith(`${consentCookie}=`));
}

function clearDocsAnalyticsCookies() {
  const streamCookie = `_ga_${googleAnalyticsId.slice(2)}`;
  for (const name of [streamCookie, "_ga", "_clck", "_clsk"]) {
    const expired = `${name}=; Max-Age=0; Path=/`;
    document.cookie = expired;
    document.cookie = `${expired}; Domain=${location.hostname}`;
    // The old docs GA4 stream and Clarity can write parent-domain cookies.
    // The generic parent-domain _ga identifier is shared by other sites.
    if (location.hostname === "docs.obot.ai" && name !== "_ga") {
      document.cookie = `${expired}; Domain=obot.ai`;
    }
  }
}

let analyticsStarted = false;

function stopAnalytics() {
  analyticsStarted = false;
  window[googleAnalyticsDisabled] = true;
  gtag("consent", "update", { analytics_storage: "denied" });
  try {
    window.clarity?.("consentv2", { analytics_Storage: "denied", ad_Storage: "denied" });
  } finally {
    window.location.reload();
  }
}

function initConsent() {
  const channel =
    typeof BroadcastChannel === "function"
      ? new BroadcastChannel("obot-docs-cookieyes")
      : undefined;
  let lastConsent = readConsentCookie();

  const syncConsent = () => {
    const consent = window.getCkyConsent?.();
    lastConsent = readConsentCookie();

    // CookieYes can report analytics as allowed by default under an opt-out
    // banner, even if the visitor did not explicitly opt in to analytics.
    if (
      consent?.activeLaw === "gdpr" &&
      consent.isUserActionCompleted === true &&
      consent.categories?.analytics === true
    ) {
      if (!analyticsStarted) {
        analyticsStarted = true;
        startAnalytics();
      }
    } else {
      if (consent?.isUserActionCompleted && consent.categories?.analytics === false) {
        clearDocsAnalyticsCookies();
      }
      if (analyticsStarted) stopAnalytics();
    }
  };

  // CookieYes loads asynchronously and exposes the current choice even if the
  // hosted banner initialized before Docusaurus's client module.
  document.addEventListener("cookieyes_banner_load", syncConsent);
  document.addEventListener("cookieyes_consent_update", () => {
    syncConsent();
    channel?.postMessage("consent-updated");
  });
  syncConsent();

  // CookieYes caches consent for this page. Reinitialize from the saved choice
  // when another docs tab or the main site changes the shared consent cookie.
  const syncExternalConsent = () => {
    if (analyticsStarted && readConsentCookie() !== lastConsent) stopAnalytics();
  };
  channel?.addEventListener("message", syncExternalConsent);
  window.cookieStore?.addEventListener("change", syncExternalConsent);
  window.addEventListener("pageshow", syncExternalConsent);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") syncExternalConsent();
  });
}

if (typeof document !== "undefined" && document.getElementById("cookieyes")) {
  initConsent();
}

const analytics: ClientModule = {
  onRouteDidUpdate({ location, previousLocation }) {
    const pagePath = location.pathname + location.search + location.hash;
    if (
      !analyticsStarted ||
      !previousLocation ||
      pagePath ===
        previousLocation.pathname + previousLocation.search + previousLocation.hash
    ) {
      return;
    }

    // Wait for Docusaurus to update the document title, as its gtag plugin does.
    setTimeout(() => {
      if (!analyticsStarted) return;
      gtag("set", "page_path", pagePath);
      gtag("event", "page_view");
    });
  },
};

export default analytics;
