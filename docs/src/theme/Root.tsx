import { useEffect, type ReactNode } from "react";
import * as CookieConsent from "vanilla-cookieconsent";
import "vanilla-cookieconsent/dist/cookieconsent.css";
import { disableAnalytics, googleAnalyticsId } from "../analytics";

export default function Root({ children }: { children: ReactNode }) {
  useEffect(() => {
    const channel =
      typeof BroadcastChannel === "function"
        ? new BroadcastChannel("obot_docs_consent")
        : undefined;
    const stopAnalytics = () => {
      try {
        disableAnalytics();
      } finally {
        window.location.reload();
      }
    };
    const syncWithdrawal = () => {
      if (
        CookieConsent.acceptedCategory("analytics") &&
        !CookieConsent.getCookie().categories?.includes("analytics")
      ) {
        stopAnalytics();
      }
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") syncWithdrawal();
    };
    channel?.addEventListener("message", syncWithdrawal);
    window.addEventListener("pageshow", syncWithdrawal);
    document.addEventListener("visibilitychange", onVisibilityChange);

    void CookieConsent.run({
      root: "#cookie-consent",
      cookie: { name: "obot_docs_consent" },
      categories: {
        necessary: { enabled: true, readOnly: true },
        analytics: {
          autoClear: {
            cookies: [
              { name: /^_ga(?:_|$)/ },
              { name: /^_cl(?:ck|sk)$/ },
              { name: `_ga_${googleAnalyticsId.slice(2)}`, domain: "obot.ai" },
              { name: /^_cl(?:ck|sk)$/, domain: "obot.ai" },
            ],
          },
        },
      },
      language: {
        default: "en",
        translations: {
          en: {
            consentModal: {
              title: "Analytics cookies",
              description:
                "We use Google Analytics and Microsoft Clarity to understand how people use the docs. Clarity can record interactions such as clicks and scrolling.",
              acceptAllBtn: "Accept analytics",
              acceptNecessaryBtn: "Reject analytics",
              showPreferencesBtn: "Cookie settings",
              footer: '<a href="https://obot.ai/privacy-policy/">Privacy policy</a>',
            },
            preferencesModal: {
              title: "Cookie settings",
              acceptAllBtn: "Accept analytics",
              acceptNecessaryBtn: "Reject analytics",
              savePreferencesBtn: "Save settings",
              closeIconLabel: "Close cookie settings",
              sections: [
                {
                  title: "Necessary",
                  description: "Remembers your cookie choice.",
                  linkedCategory: "necessary",
                },
                {
                  title: "Analytics",
                  description:
                    "Google Analytics measures docs usage. Microsoft Clarity records interactions to help us improve the docs.",
                  linkedCategory: "analytics",
                },
              ],
            },
          },
        },
      },
      onFirstConsent: ({ cookie }) => {
        if (!cookie.categories.includes("analytics")) {
          channel?.postMessage("withdraw");
        }
      },
      onChange: ({ changedCategories }) => {
        if (
          changedCategories.includes("analytics") &&
          !CookieConsent.acceptedCategory("analytics")
        ) {
          channel?.postMessage("withdraw");
          stopAnalytics();
        }
      },
    });

    return () => {
      channel?.close();
      window.removeEventListener("pageshow", syncWithdrawal);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, []);

  return (
    <>
      {children}
      <div id="cookie-consent" />
    </>
  );
}
