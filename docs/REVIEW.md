# Review notes

- Check Markdown source fidelity against unmodified source, independently of the exporter’s preprocessing. Reusing its heading/admonition preparation in the expected-value parser previously concealed corruption inside fenced examples.
- Keep Markdown discovery links conditional on export eligibility. Unlisted documents still have production HTML pages but intentionally have no Markdown export; drafts likewise have no production export.
- Preserve source fragment destinations independently of Markdown renderers’ automatic heading IDs. Explicit IDs do not consume Docusaurus heading counters, and synthetic titles must not steal section or non-heading anchors; collision checks must use semantic heading text before HTML serialization.
- Verify analytics withdrawal on a built site with a second open tab and with first-party cookies on both the docs hostname and its parent domain. Vendor scripts can outlive the page that stored consent, and an expiration on one hostname does not clear cookies scoped to another. Limit parent-domain GA4 cleanup to the docs measurement ID so unrelated Obot sites keep their own analytics cookies.
- Keep history-based page view collection disabled in the GA4 web stream while the docs send page views on Docusaurus navigation. Enabling both can count a navigation twice.
- Require an explicit CookieYes analytics opt-in before loading docs analytics. An opt-out banner can report analytics as allowed by default, so verify the published CookieYes banner rules as well as the consent API response.
