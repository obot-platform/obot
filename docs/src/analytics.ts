import type { ClientModule } from "@docusaurus/types";

export const googleAnalyticsId = "G-PEVETR00V7";

declare global {
  interface Window {
    gtag?: (...args: unknown[]) => void;
    clarity?: (...args: unknown[]) => void;
    "ga-disable-G-PEVETR00V7"?: boolean;
  }
}

export function disableAnalytics() {
  window[`ga-disable-${googleAnalyticsId}`] = true;
  window.gtag?.("consent", "update", { analytics_storage: "denied" });
  window.clarity?.("consentv2", {
    analytics_Storage: "denied",
    ad_Storage: "denied",
  });
}

const analytics: ClientModule = {
  onRouteDidUpdate({ location, previousLocation }) {
    const pagePath = location.pathname + location.search + location.hash;
    if (
      !window.gtag ||
      !previousLocation ||
      pagePath ===
        previousLocation.pathname + previousLocation.search + previousLocation.hash
    ) {
      return;
    }

    // Wait for Docusaurus to update the document title, as its gtag plugin does.
    setTimeout(() => {
      if (window[`ga-disable-${googleAnalyticsId}`]) return;
      window.gtag?.("set", "page_path", pagePath);
      window.gtag?.("event", "page_view");
    });
  },
};

export default analytics;
