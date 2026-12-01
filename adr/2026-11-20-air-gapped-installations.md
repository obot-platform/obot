# 2026-11-20: Air-gapped installations

- **Status:** Accepted
- **Date:** 2026-11-20
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/field-issues#72](https://github.com/obot-platform/field-issues/issues/72) — air-gapped
  installations, including fully offline licensing.

## Context

An air-gapped installation can't reach Obot's services, GitHub, or `ghcr.io`. Before this change:

- An operator had to find and set each outbound setting: turn off product analytics, update checks, and the MCP
  Tester model proxy, and point both default catalogs at mirrors before first startup. The system MCP catalog is
  small, versioned with Obot, and needed for features such as filters, but an operator had to mirror its Git
  repository just to get it.
- An installation couldn't be licensed. Obot validates a Keygen license key with `https://license.obot.ai` at startup,
  daily, and when a key is added, and a key can't carry its entitlements with it: Keygen only returns them from the
  validation call. Keygen can check a license out as a license file instead: the license, its entitlements, and an
  expiry, signed with the account's Ed25519 key.
- Obot pulls its own images from `ghcr.io/obot-platform`: the MCP base, HTTP webhook, and OpenAPI images, the Claude
  runner and Substrate worker images, and the images of system catalog entries. An operator had to override each
  image setting by hand, couldn't redirect system catalog images at all, and had no published list of what to
  mirror.

## Decision

### Air-gap mode

**One switch.** `OBOT_SERVER_AIRGAP=true` marks an installation as air-gapped. At startup, before anything reads the
settings, [`applyAirgap`](../pkg/services/config.go) rewrites them:

- Obot never contacts Obot's services. Product analytics, update checks, and the MCP Tester model proxy are off,
  overriding `OBOT_SERVER_PRODUCT_ANALYTICS_MODE`, `OBOT_SERVER_DISABLE_UPDATE_CHECK`, and
  `OBOT_SERVER_MODEL_PROXY_URL`. `OBOT_SERVER_LLM_GATEWAY_MODEL_DATA_URL` becomes `off` while it's the default, since
  the image bundles the model data; another URL is an operator's own mirror and is kept.
- Obot never contacts the license service. License keys and Community registration are refused, a stored license key
  isn't used, and only a license file licenses the installation. Obot doesn't start with a license key configured.
- The default MCP catalog doesn't include Obot's catalog on GitHub. Admins bring their own, with
  `OBOT_SERVER_DEFAULT_MCPCATALOG_PATH` or in the UI.
- The default system MCP catalog is the copy the image ships at `/system-mcp-catalog`, unless
  `OBOT_SERVER_DEFAULT_SYSTEM_MCPCATALOG_PATH` points somewhere other than Obot's repository on GitHub.

**For new installations.** Air-gap mode is set before first startup. The default catalogs are created once, then, so
the catalog changes apply to an installation that starts air-gapped.

**System catalog in the image.** The image build clones Obot's system MCP catalog into `/system-mcp-catalog`, and the
build fails if it can't. CI resolves the catalog's branch to one commit and builds every platform from it, and the
release's image list reads the same commit. Catalog sync already reads a catalog from a local directory, and the API
already accepts the configured default path as a source, so an air-gapped installation's system catalog is an ordinary
local source and needs no code of its own.

### Offline license files

**A license file licenses an air-gapped installation without any network call.** An administrator uploads the file
on the License page, sends it to `PUT /api/license` as `licenseFile`, or configures its contents with
`OBOT_SERVER_LICENSE_FILE`. The file grants the entitlements it carries.

**Only air-gapped installations use license files.** With `OBOT_SERVER_AIRGAP`, only a license file licenses the
installation and license keys are refused. Without it, an uploaded file is refused, a configured one refuses startup,
and a stored one is ignored, so licensing works exactly as it does with keys alone.

**Verification.** [`verifyLicenseFile`](../pkg/license/licensefile.go) verifies and decodes the file with keygen-go,
the Keygen library Obot already uses for license keys, against the public key in
[`keygen.pem`](../pkg/license/keygen.pem). That is the public key of Obot's Keygen account, embedded in the binary at
build time. It then requires Obot's Keygen product, the same one license keys are validated against.

A file expires at the earlier of the license's expiry and the file's own, and a file with neither doesn't expire. The
expiry is checked against the clock on every read, so a file expires without a restart.

**Precedence and storage.** In an air-gapped installation, the license in effect is the configured license file, else
the stored one. An uploaded file is stored in its own property, `obot-license-file`. Deleting it leaves the installation
unlicensed.

**No network.** While a file is in effect, Obot makes no Keygen calls, and `LicenseKey` returns nothing, so nothing can
forward a key.

**A bad file never stops the server.** A file that can't be verified, or that has expired, leaves the
installation unlicensed, logs the reason, and shows it to administrators on the License page. Startup is refused only
for settings that contradict each other: a license file configured without `OBOT_SERVER_AIRGAP`, a license key
configured with it, or a license file in the license key setting.

### Image mirror

**Registry rewrite.** `OBOT_SERVER_IMAGE_REGISTRY` names a registry, with an optional path, that mirrors Obot's images.
[`imageregistry.Rewrite`](../pkg/imageregistry/imageregistry.go) replaces `ghcr.io` in any image under
`ghcr.io/obot-platform/` with it, keeping the repository path and tag or digest:
`ghcr.io/obot-platform/x:v1` becomes `registry.example.com/mirror/obot-platform/x:v1`. Obot applies it at startup to
every image setting, and on each sync to the containerized images of system catalog entries. Images outside
`ghcr.io/obot-platform/`, and every image in admins' own MCP catalogs and servers, are used as written.

**Release image list.** [`tools/list-images`](../tools/list-images/main.go) runs in the release build and lists the
Obot server images for the release tag, the default of every server setting named `*Image`, the images in the system
MCP catalog commit the image ships, and the images the Helm chart deploys with Substrate on, which it
finds by rendering the chart and scanning for image keys, including the worker image the chart passes to Obot. The
release publishes the list as `images.txt`, for scripts that mirror Obot's images to
`<registry>/<path without ghcr.io/>`. It also publishes [`airgap-images.sh`](../tools/airgap-images.sh), which saves
every listed image to an archive and, inside the air gap, pushes each one to `<registry>/<path without its registry's
host>`.

## Rationale

### Air-gap mode

- **Rewriting settings at startup** keeps every downstream consumer unchanged: they see the same values an operator
  could have set by hand.
- **Files in the image, not embedded in the binary.** A local directory is a source the catalog code already
  supports, and a fixed path in the image is the same on every replica and across upgrades. Embedding the catalog in
  the binary would cover release binaries too, but needs a build step to fetch it, a package to hold it, a source
  only the system catalog understands, and a release job to share one copy between builds.
- **Not shipping the MCP catalog** keeps a large, fast-moving catalog of mostly internet-dependent servers out of the
  release. An air-gapped operator chooses what to offer.

### Offline license files

- **Keygen license files rather than our own format.** Obot's licenses already live in Keygen, and check-out produces
  the signed file with no new issuing service.
- **The public key is embedded.** Someone who can change configuration or the database still can't make Obot trust
  their own key. The key is public, so it's committed with the source.
- **The product is checked, policies aren't.** The product id is already a constant used for license keys, so checking
  it adds no release-time configuration. Pinning policies would need a release for every new offline policy. Who may
  check a license out is controlled in Keygen, through license permissions.
- **No rules of Obot's own about what a file contains.** Obot accepts what Keygen issued, as it does for a license
  key: whether a file expires and which entitlements it carries are decided at check-out.
- **Files only with air-gap mode, and only files in it.** One switch decides how an installation is licensed, so a
  file and a key never compete. An installation that can reach the license service keeps the key's online checks,
  suspension, and revocation. An air-gapped one can't check a key at all, and as a new installation it has no stored
  key to keep working.
- **A separate stored property.** Releases without license file support never read a file as a license key.
- **Unlicensed rather than down.** An expired or stored file that fails verification already left the installation
  unlicensed. A configured file does the same, so a damaged copy or a rotated key can't take the server down.

### Image mirror

- **Rewriting only the images Obot itself chooses** keeps the setting predictable. MCP catalogs are the admin's: an
  air-gapped installation starts without Obot's catalog, and the images in a catalog an admin adds are theirs to
  place.
- **Keeping the path** matches how `crane copy` and `skopeo copy` scripts mirror a list, and keeps digests valid.
- **Scanning at build time** instead of a CLI command keeps the list out of the product surface, and reading settings
  by name makes a new image setting appear in the list without a code change.

## Consequences

### Air-gap mode

- An air-gapped installation's system catalog changes only with an Obot upgrade.
- A release binary run outside the image has no `/system-mcp-catalog`. An air-gapped installation that runs one
  points `OBOT_SERVER_DEFAULT_SYSTEM_MCPCATALOG_PATH` at its own copy.
- The skill repository and MDM assets still have their own settings.

### Offline license files

- Expiry and entitlements change only with a new file.
- The system clock is trusted, so a clock set back extends a file's life.
- A file issued without an expiry can't be withdrawn: suspension and revocation in Keygen never reach an issued file.
- Moving an installation into or out of air-gap mode changes how it's licensed: a stored key and a stored file each
  stay in the database, and only the one the mode uses is in effect.
- A leaked file works on any installation until it expires. The file embeds the license key, so Obot treats it as a
  secret: it's stored like the key, the Helm chart only takes it under `secret`, and logs and error messages never
  include its contents.
- A license holder who can check their own license out of Keygen can run it offline, without machine activation, until
  it expires. Keygen license permissions decide who can.
- Rotating the signing key needs an Obot release, and files signed with the old key then grant nothing.
- keygen-go has three gaps that Obot covers itself. It panics on a file whose envelope is null or names no algorithm,
  so verification recovers and refuses the file. Its `Decode` doesn't check the signature, so it only runs on a file
  that verified. It doesn't expose the license's product, so Obot reads that from the verified dataset.
- keygen-go also compares the file with the host's clock. Obot ignores that result and checks the expiry itself, so
  the same rule applies to every read.
- Upload a file only once every replica runs a release with license file support, since older replicas don't see it.

### Image mirror

- A new image setting must end in `Image`. The rewrite and the list both find settings by that name.
- The Obot server image itself is still set by the deployment: `image.repository` in Helm, or the `docker run` image.
- Images that MCP servers pull for themselves, and `npx` and `uvx` packages, aren't covered.
- The Helm chart, not Obot, deploys Substrate's own components, so the rewrite doesn't reach them. An air-gapped
  Substrate install also sets the chart's `substrate.image.repository` and `substrate.resourceInstallerImage` to the
  mirror.
- `images.txt` also lists images that aren't Obot's: kubectl, Envoy, Postgres, and the Kubernetes pause image. The
  Substrate chart hard-codes the last three, so the cluster's container runtime has to be configured to pull them
  from a mirror. Making them chart values is follow-up work.

## References

- [Server configuration](../pkg/services/config.go), the [image build](../Dockerfile), and
  [catalog sync](../pkg/controller/handlers/mcpcatalog/mcpcatalog.go)
- [License provider](../pkg/license/provider.go), [license file verifier](../pkg/license/licensefile.go), and
  [license API](../pkg/api/handlers/license.go)
- [Keygen license files](https://keygen.sh/docs/api/cryptography/#cryptographic-lic-format) and
  [license check-out](https://keygen.sh/docs/api/licenses/#licenses-actions-check-out)
- [Image registry rewrite](../pkg/imageregistry/imageregistry.go) and [image list](../tools/list-images/main.go)
- [Air-gapped installations](../docs/docs/installation/network-requirements.md#restricted-and-air-gapped-installations)
