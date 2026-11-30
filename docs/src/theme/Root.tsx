import { useEffect, type ReactNode } from "react";
import * as CookieConsent from "vanilla-cookieconsent";
import "vanilla-cookieconsent/dist/cookieconsent.css";

export default function Root({ children }: { children: ReactNode }) {
  useEffect(() => {
    void CookieConsent.run({
      root: "#cookie-consent",
      cookie: { name: "obot_docs_consent" },
      categories: {
        necessary: { enabled: true, readOnly: true },
        analytics: {
          autoClear: {
            cookies: [{ name: /^_ga(?:_|$)/ }, { name: /^_cl(?:ck|sk)$/ }],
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
      onChange: ({ changedCategories }) => {
        if (
          changedCategories.includes("analytics") &&
          !CookieConsent.acceptedCategory("analytics")
        ) {
          window.location.reload();
        }
      },
    });
  }, []);

  return (
    <>
      {children}
      <div id="cookie-consent" />
    </>
  );
}
