---
title: Network requirements
toc_max_heading_level: 4
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

# Network requirements

This page lists the outbound connections Obot makes to hosts outside your deployment, what each one is for, and how to
change or avoid it. Use it to write firewall or egress rules, or to plan an installation with restricted internet
access.

Connections inside your deployment, such as to PostgreSQL, the Kubernetes API, and MCP server pods, aren't listed.
With some cloud authentication methods, Obot also reaches the cloud instance metadata endpoint (`169.254.169.254`).

## Connections from the Obot server

The Obot server makes these connections on a default installation, whichever MCP runtime you use.

To allow all of them, allow outbound HTTPS to:

- `license.obot.ai`
- `upgrade-server.obot.ai`
- `github.com`, `release-assets.githubusercontent.com`, and `objects.githubusercontent.com`
- `model-service.obot.ai`

### License validation

- **Destination:** `https://license.obot.ai`
- **When:** At startup, every 24 hours, and when a key is added, changed, or rechecked. Only when a license key is
  configured.
- **If it fails:** Obot keeps the entitlements from the last successful check until the license's last known expiration date. See
  [How Obot validates a license](../enterprise/overview.md#how-obot-validates-a-license).
- **To change or avoid it:** Required to use a license key.
  [Air-gapped installations](#restricted-and-air-gapped-installations) use an
  [offline license file](#offline-license-files) instead, which Obot verifies without this connection.

### Update checks, registration, and product analytics

- **Destination:** `https://upgrade-server.obot.ai`
- **When:** Update checks every 24 hours. [Community registration](../enterprise/overview.md#registering-obot-community)
  when an administrator registers. [Product analytics](../configuration/product-analytics.md) once a day, with
  administrator consent, or always when `OBOT_SERVER_PRODUCT_ANALYTICS_MODE=on`.
- **If it fails:** Not fatal. Registration fails with an error.
- **To change or avoid it:** `OBOT_SERVER_DISABLE_UPDATE_CHECK=true` stops update checks, and
  `OBOT_SERVER_PRODUCT_ANALYTICS_MODE=off` stops analytics. `OBOT_SERVER_AIRGAP=true` stops all three.
  `OBOT_UPGRADE_SERVER_URL` changes the host for all three.

### Default MCP catalogs

- **Destination:** `https://github.com` (`obot-platform/mcp-catalog` and `obot-platform/system-mcp-catalog`)
- **When:** At startup and every hour.
- **If it fails:** The catalog keeps its existing entries and shows a sync error.
- **To change or avoid it:** Set `OBOT_SERVER_DEFAULT_MCPCATALOG_PATH` and `OBOT_SERVER_DEFAULT_SYSTEM_MCPCATALOG_PATH`
  to a local directory or an internal Git mirror before first startup. They only take effect when the catalogs are first
  created. On a host other than GitHub, GitLab, or Bitbucket, the repository path in a mirror URL must end in `.git`,
  optionally followed by `/<branch>`. Otherwise Obot fetches it as a single file instead of cloning it. Without a
  branch, Obot uses `main`, but the default catalogs use the `v2-schema` branch, so include it, for example
  `https://git.example.com/obot/mcp-catalog.git/v2-schema`. A new installation with `OBOT_SERVER_AIRGAP=true` uses
  neither: see [Restricted and air-gapped installations](#restricted-and-air-gapped-installations).

### Default skill repository

- **Destination:** `https://github.com` (`obot-platform/skills`)
- **When:** Every hour. The repository is created on first startup.
- **If it fails:** The repository shows a sync error.
- **To change or avoid it:** Set `OBOT_DEFAULT_SKILL_REPO_URL` to the HTTPS URL of an internal Git mirror before first
  startup, or delete the skill repository in the admin UI. On a host other than GitHub, GitLab, or Bitbucket, the URL
  must end in `.git`, for example `https://git.example.com/obot/skills.git`. A local path isn't supported, and Obot
  doesn't start if the value isn't an HTTPS Git URL.

### Obot Sentry MDM assets

- **Destination:** `https://github.com`, `https://release-assets.githubusercontent.com`, and
  `https://objects.githubusercontent.com` (the `obot-platform/obot-sentry` release tarball)
- **When:** When the source changes, and every hour until it succeeds.
- **If it fails:** Not fatal. [Obot Sentry](../device-management/how-sentry-works.md) MDM assets aren't available until
  it succeeds.
- **To change or avoid it:** Set `OBOT_SERVER_MDM_ASSET_SOURCE` to a local directory, a local tar archive, or an
  internal URL.

### Model pricing

- **Destination:** `https://upgrade-server.obot.ai/v1/model-data` (`pricing.json` and `model-parameters.json`)
- **When:** At startup and every 6 hours.
- **If it fails:** Not fatal. The LLM gateway keeps its current model prices. Obot's published images and release
  binaries include a copy of them.
- **To change or avoid it:** Set `OBOT_SERVER_LLM_GATEWAY_MODEL_DATA_URL` to an HTTP(S) URL for an internal mirror
  that serves the same files, or to `off` to use only the included copy. `OBOT_UPGRADE_SERVER_URL` doesn't change it.
  [Air-gap mode](#restricted-and-air-gapped-installations) sets it to `off` unless it points at a mirror.

### MCP server tester model

- **Destination:** `https://model-service.obot.ai`
- **When:** When a user runs the [MCP server tester](../mcp-gateway/inspector.md), and when an admin opens
  **Platform > Settings** to show model service usage. Only when the LLM gateway has no providers, a valid license is
  present, and **Enable Model Proxy** is on under **Platform > Settings > Model Proxy**.
- **If it fails:** The tester can't generate, and **Platform > Settings** shows model service usage as N/A.
- **To change or avoid it:** Add a provider to the LLM gateway, turn off **Enable Model Proxy**, or turn it off with
  `OBOT_SERVER_AIRGAP=true` or by setting `OBOT_SERVER_MODEL_PROXY_URL` to an empty string.

Startup doesn't depend on any of these. Obot starts without internet access, and the affected features recover once
the destination is reachable.

## Connections for MCP servers

Where MCP server traffic comes from depends on the MCP runtime: the Docker host when Obot runs MCP servers with
Docker, or the cluster's nodes and pods when it runs them on Kubernetes. Both runtimes need:

| Destination | Purpose | When | How to change or avoid it |
|---|---|---|---|
| `ghcr.io` | MCP server base images (`ghcr.io/obot-platform/mcp-images/*`) and the images of system MCP servers | Each time an MCP server starts | [Mirror Obot's images](#mirror-obots-images) and set `OBOT_SERVER_IMAGE_REGISTRY`, or set `OBOT_SERVER_MCPBASE_IMAGE`, `OBOT_SERVER_MCPHTTPWEBHOOK_BASE_IMAGE`, and `OBOT_SERVER_MCPOPEN_APIIMAGE` individually. See [Server configuration](../configuration/server-configuration.md). |
| The registry of each containerized MCP server's image | The MCP server's image | Each time the MCP server starts | Use images from a registry you can reach |
| `registry.npmjs.org`, `pypi.org`, `files.pythonhosted.org` | Packages for `npx` and `uvx` MCP servers, downloaded by the MCP server container | Each time one of those MCP servers starts | Set a registry env var on each `npx` or `uvx` server, for example a static `NPM_CONFIG_REGISTRY` or `UV_INDEX_URL` value. Obot has no global setting for this. Or use containerized MCP servers with images in your registry. |
| Whatever each MCP server calls | The MCP server's own work, such as a SaaS API | While the MCP server runs | Depends on the MCP server |

If an MCP server's image or packages can't be downloaded, that MCP server doesn't start. Other MCP servers and the rest
of Obot keep working.

### Docker runtime

- The Docker daemon pulls the images, so it needs registry access and uses its own proxy configuration, not Obot's.
  Obot asks for a pull each time an MCP server starts, and falls back to a local copy only when the registry refuses
  the pull, not when it can't be reached.
- Short-lived setup containers also use `OBOT_SERVER_MCPBASE_IMAGE`. They're needed for every `npx` and `uvx` server
  and for any MCP server with file configuration, including containerized servers. Setup pulls the image only if the
  Docker host doesn't already have it. Mirror and configure this image even if you don't use `npx` or `uvx` servers.
- MCP server containers reach the internet through the Docker host's network.

### Kubernetes runtime

- The kubelet on each node pulls the images, with `imagePullPolicy: Always`, so nodes need registry access each time
  an MCP server pod starts. For private registries, use
  [image pull secrets](../configuration/mcp-deployments-in-kubernetes.md#image-pull-secrets).
- MCP server pods reach the internet through the cluster's network. Restrict it with the
  [network policy for MCP servers](./kubernetes-deployment.md#network-policy-for-mcp-servers) or
  [MCP server egress control](../configuration/mcp-server-egress-control.md).
- The Obot container image, and the images for any other part of your deployment, are pulled by the cluster from
  `ghcr.io`, not by Obot.

## Connections that depend on your configuration

These connections only happen when you configure the feature, and go to the destination you configure.

| Feature | Destination |
|---|---|
| [Auth providers](../configuration/auth-providers.md) | Your identity provider: GitHub, Google, Entra, Okta, JumpCloud, Keycloak, PingFederate, or Auth0 |
| [LLM gateway providers](../configuration/model-providers.md) | The configured model API, for example `api.openai.com`, `api.anthropic.com`, Azure OpenAI and Azure AI Foundry endpoints, or `bedrock-mantle.<region>.api.aws` |
| [Guardrails](../functionality/guardrails.md) | The guardrail service you configure, such as Lakera, Azure AI Content Safety, Google Model Armor, or a self-hosted Presidio. LLM judge guardrails use the LLM gateway's providers. |
| Remote MCP servers | The server's URL, plus its OAuth authorization server for discovery, dynamic client registration, and token exchange |
| MCP catalogs and skill repositories added by an admin | The repository host over HTTPS, usually `github.com`, `gitlab.com`, or `bitbucket.org`. For GitHub and GitLab, Obot also calls `api.github.com` or `gitlab.com/api/v4` to check the repository size before cloning. |
| OAuth clients connecting to Obot | The client's Client ID Metadata Document URL and `jwks_uri`, when the client uses them |
| [Encryption providers](../security/credentials.md) | AWS KMS, Google Cloud KMS, or Azure Key Vault. Obot doesn't start if the provider can't be reached. |
| Audit log storage and exports | Amazon S3 or an S3-compatible endpoint, Google Cloud Storage, or Azure Blob Storage |
| Image pull secrets for Amazon ECR (Kubernetes only) | AWS STS and ECR, about an hour before each token expires |
| MCP server egress control (Kubernetes only) | The Helm repository in `OBOT_SERVER_MCPNETWORK_POLICY_PROVIDER_CHART_REPO`, at startup. Obot doesn't start if it can't fetch the chart. Set `OBOT_SERVER_MCPNETWORK_POLICY_PROVIDER_CHART_PATH` to use a local chart instead. |
| [Claude Environments](../claude-environments/overview.md) | Anthropic, your container registry, and your snapshot storage. See [Cluster requirements](../claude-environments/cluster-requirements.md). |

## Connections from users' browsers

The Obot UI loads these from the user's browser:

- Fonts from `fonts.googleapis.com` and `fonts.gstatic.com`
- Code highlighting styles from `cdnjs.cloudflare.com`
- MCP server icons from the URLs in the catalog. The Obot server also fetches an icon URL when the MCP registry API
  needs its image type and the file extension doesn't show it.
- Embedded videos from YouTube in in-app guides

The UI works without them, with fallback fonts and missing icons.

## Using an HTTP proxy

The Obot server honors the standard `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY` environment variables for its own
requests, including license validation, update checks, catalog and skill syncs, model pricing, the LLM gateway's
calls to every provider, and remote MCP servers. Auth providers, the encryption providers, and Claude Environments
also receive them, along with the `SSL_CERT_FILE` and `SSL_CERT_DIR` CA bundle variables. Claude Environments also
receive `NODE_EXTRA_CA_CERTS`.
Obot sets the proxy on every LLM gateway provider, unless `NO_PROXY` excludes the provider's endpoint or the provider
has its own proxy.

Some connections don't go through the proxy:

- **MCP servers** don't receive the proxy variables. Set them in each MCP server's environment if they need them.
- **Image pulls** use your container runtime's proxy configuration, not Obot's.

Remote MCP servers, MCP OAuth, OpenAPI imports, and catalogs fetched from a plain URL go through Obot's
protection against requests to local and private networks. For those connections:

- Obot resolves the destination hostname with its own DNS before sending the request through the proxy, so it needs
  DNS resolution for external hosts.
- The proxy itself may be on localhost or a private IP address. Obot checks the destination of each request, not the
  address of the proxy it goes through.

License validation, update checks, model pricing, and Git clones don't have these restrictions.

## Trusting a private certificate authority

If remote MCP servers, MCP OAuth endpoints, or OpenAPI APIs use certificates issued by a private certificate
authority (CA), add the CA certificates to the Helm values. Obot adds them to its own system trust store for remote
MCP and MCP OAuth traffic, so the public certificates in that store keep working and you don't need to maintain a
merged bundle. OpenAPI-generated MCP servers receive the bundle through their standard CA environment variables.
For example:

```yaml
mcpCACertificate:
  content: |
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
```

Set `mcpCACertificate.existingSecret` to the name of an existing Secret in the release namespace instead of
`content`. `mcpCACertificate.secretKey` selects the PEM bundle's key and defaults to `ca-bundle.crt`.

Outside Helm, point `OBOT_SERVER_MCP_EXTRA_CA_CERTS` at a PEM bundle of additional CA certificates. Obot applies it
to its own remote MCP, MCP OAuth, and OpenAPI import clients, and passes it to OpenAPI-generated MCP servers.

## Restricted and air-gapped installations

To run Obot without internet access:

1. Set `OBOT_SERVER_AIRGAP=true` before first startup. Obot then:
   - Never contacts Obot's services. Product analytics, update checks, and the MCP server tester's hosted model are
     off, whatever their own settings say. Model price downloads are off too, unless
     `OBOT_SERVER_LLM_GATEWAY_MODEL_DATA_URL` points at an internal mirror.
   - Never contacts the license service. License keys and Community registration aren't available, a license key
     stored earlier isn't used, and only an [offline license file](#offline-license-files) licenses the installation.
     Obot doesn't start if `OBOT_SERVER_LICENSE_KEY` is also set.
   - Creates the default MCP catalog without Obot's catalog from GitHub. To start with entries, point
     `OBOT_SERVER_DEFAULT_MCPCATALOG_PATH` at a local copy or an internal Git mirror of a catalog, or add sources in
     the UI later.
   - Uses the copy of the system MCP catalog that ships in the Obot image, unless
     `OBOT_SERVER_DEFAULT_SYSTEM_MCPCATALOG_PATH` points at a local copy or an internal Git mirror.

   Air-gap mode is for new installations: the default catalogs are created at first startup.
2. [Mirror Obot's images](#mirror-obots-images) and set `OBOT_SERVER_IMAGE_REGISTRY` to the mirror.
3. Before first startup, point `OBOT_DEFAULT_SKILL_REPO_URL` at the HTTPS URL of an internal Git mirror of the skills
   repository. On a host other than GitHub, GitLab, or Bitbucket, the repository path must end in `.git`.
4. Point `OBOT_SERVER_MDM_ASSET_SOURCE` at a local copy or an internal URL.
5. Use containerized MCP servers with images in your registry, or set a registry env var, such as
   `NPM_CONFIG_REGISTRY` or `UV_INDEX_URL`, on each `npx` and `uvx` server.
6. Use an auth provider and LLM gateway providers that you can reach.
7. To license the installation, install an [offline license file](#offline-license-files).

### Mirror Obot's images {#mirror-obots-images}

Each Obot release, starting with v0.29.0, publishes `images.txt` with its assets on GitHub. It lists every image the
release pulls by default: the Obot server image, the MCP base images, the Claude runner image, the images in the
system MCP catalog, and the images the Helm chart deploys with Substrate.

Copy Obot's images, the ones under `ghcr.io/obot-platform/`, into your registry under the same path without
`ghcr.io/`, for example with [crane](https://github.com/google/go-containerregistry/tree/main/cmd/crane):

```bash
grep '^ghcr.io/obot-platform/' images.txt | while read -r image; do
  crane copy "$image" "registry.example.com/mirror/${image#ghcr.io/}"
done
```

If no machine reaches both the internet and your registry, [carry the images in with `airgap-images.sh`](#carry-images-into-an-air-gap) instead.

Then set `OBOT_SERVER_IMAGE_REGISTRY=registry.example.com/mirror`, starting with the registry's host. Obot pulls these
images from the mirror instead of `ghcr.io`: the MCP base images, the Claude runner and Substrate worker images, and the
images of system MCP catalog entries. It uses every other image as written, including all images in your MCP catalogs.
`OBOT_SERVER_IMAGE_REGISTRY` doesn't change the Obot server image itself, so set it where you deploy Obot: the
`image.repository` Helm value, or the image in your `docker run` command. Mirror and run `obot` whether or not you
have an enterprise license. `obot-enterprise:<tag>` is the same build as `obot:<tag>`, so `images.txt` doesn't list it.

The Helm chart, not Obot, deploys Substrate's own components, so `OBOT_SERVER_IMAGE_REGISTRY` doesn't reach them. If
you enable Substrate, point the chart at your mirror too, using the kubectl image's tag and digest from `images.txt`:

```yaml
substrate:
  image:
    repository: registry.example.com/mirror/obot-platform/substrate
  resourceInstallerImage: <the kubectl image in your registry>
```

The other images in `images.txt` aren't Obot's: kubectl, Envoy, Postgres, and the Kubernetes pause image. Mirror them
the way your registry and container runtime expect, or use the paths `airgap-images.sh` pushes them to. The Substrate
chart writes the Envoy, Postgres, and pause images directly into its templates, and no setting changes them, so
configure your cluster's container runtime to pull them from your mirror. A runtime mirror for Docker Hub looks for
official images such as Postgres under `library/`.

#### Carry the images into an air gap {#carry-images-into-an-air-gap}

`airgap-images.sh` saves every image in `images.txt` to one archive on a machine with internet access, and loads the
archive into your registry inside the air gap. Releases publish it next to `images.txt`, and it's in the Obot
repository at `tools/airgap-images.sh`. It works with any release's `images.txt`.

You need on both machines:

- Bash and [crane](https://github.com/google/go-containerregistry/tree/main/cmd/crane). crane is a single binary, so
  carry it in with the archive.
- Free disk space for about twice the images' size. `save` builds the archive next to where it writes it, and `load`
  extracts the archive under `TMPDIR`, which you can point at a larger disk.

1. On the machine with internet access, save the images:

   ```bash
   bash airgap-images.sh save images.txt obot-images.tar
   ```

2. Carry `obot-images.tar`, `airgap-images.sh`, and crane into the air gap.
3. Log crane in to your registry, then load the images:

   ```bash
   crane auth login registry.example.com --username <user> --password-stdin
   bash airgap-images.sh load obot-images.tar registry.example.com/mirror
   ```

`load` pushes each image under its path without its registry's host, so Obot's images land where
`OBOT_SERVER_IMAGE_REGISTRY` expects them:

| Image in `images.txt` | Pushed to |
| --- | --- |
| `ghcr.io/obot-platform/obot:v0.30.0` | `registry.example.com/mirror/obot-platform/obot:v0.30.0` |
| `registry.k8s.io/pause:3.10.2@sha256:…` | `registry.example.com/mirror/pause:3.10.2` |
| `postgres:18-alpine@sha256:…` | `registry.example.com/mirror/library/postgres:18-alpine` |

Each image keeps every platform it's built for and its digest. An image listed with a tag and a digest is pushed by
its tag, and one listed by digest alone is pushed by digest. Point the Obot server image at the mirror too, for
example `image.repository: registry.example.com/mirror/obot-platform/obot` in Helm. Use `obot` with an enterprise
license too, since `obot-enterprise` is the same build.

Setting a URL variable to an empty string doesn't turn the feature off, except for `OBOT_SERVER_MODEL_PROXY_URL`: Obot
ignores empty values and uses the default. Point the variable at an internal mirror instead, or at a local path where
that setting supports one.

### Offline license files {#offline-license-files}

An air-gapped installation (`OBOT_SERVER_AIRGAP=true`) is licensed with an offline license file instead of a license
key, and only an air-gapped installation uses one. Obot verifies the file locally and makes no licensing network
requests. Offline license files need Obot v0.29.0 or later.

#### Get a license file {#get-a-license-file}

[Contact Obot](https://obot.ai/contact-us/) or your account team. You receive a file, for example `obot-license.lic`,
that starts with `-----BEGIN LICENSE FILE-----`. It contains your license key, so keep it secret.

#### Install a license file {#install-a-license-file}

Upload the file on the **License** page, or configure it with `OBOT_SERVER_LICENSE_FILE`. Obot refuses to start with
`OBOT_SERVER_LICENSE_FILE` set unless `OBOT_SERVER_AIRGAP=true`, or with `OBOT_SERVER_LICENSE_KEY` set when it is.

<Tabs>
  <TabItem value="upload" label="Upload" default>

As an administrator, open the **License** page and drop the file anywhere on it, or select **Upload License File**.
Obot installs it straight away. You can also send `PUT /api/license` with `{"licenseFile": "<contents>"}`.

Obot rejects a file that can't be verified or has expired, shows the reason, and keeps the current license. Every
replica uses an accepted file from its next request, without a restart. Uploading isn't available while
`OBOT_SERVER_LICENSE_FILE` or `OBOT_SERVER_LICENSE_KEY` is set.

Upload a file only once every replica runs a release with license file support, since older replicas don't see it.

  </TabItem>
  <TabItem value="docker" label="Docker">

Set `OBOT_SERVER_LICENSE_FILE` to the file's contents. Add this to the `docker run` command from
[Docker](./docker-deployment.md):

```bash
-e OBOT_SERVER_LICENSE_FILE="$(cat obot-license.lic)"
```

  </TabItem>
  <TabItem value="helm" label="Helm">

Add the file to your Helm values under `secret`, not `config`, indenting every line:

```yaml
secret:
  OBOT_SERVER_LICENSE_FILE: |
    -----BEGIN LICENSE FILE-----
    ...
    -----END LICENSE FILE-----
```

Run `helm upgrade` with these values, and the chart restarts the pods. Include them in every later `helm upgrade`, or
the upgrade removes the file and restarts the pods without a license.

With `secret.existingSecret`, add an `OBOT_SERVER_LICENSE_FILE` key with the file's contents to that Secret instead,
then run `kubectl rollout restart deployment/<deployment>`. The chart doesn't restart pods when an existing Secret
changes.

  </TabItem>
</Tabs>

#### Check the License page {#confirm-the-license-file}

The **License** page shows **License File** with its expiration date, a **Valid** badge, and the license's
features. At startup, a configured file logs `license file verified` with its status and expiration date.

#### Expiration {#license-file-expiration}

A license file's expiration date and entitlements are fixed when it's issued; only a new file changes them. A file
issued without an expiration date doesn't expire.

When the file expires, Obot behaves as if no license were installed, immediately and with no grace period. See
[License compliance](../enterprise/overview.md#license-compliance). Each replica checks the file against its own clock,
so keep server clocks accurate. A configured file that has expired doesn't stop Obot from starting, but Obot starts
without a license.

#### Replace a license file {#replace-a-license-file}

Request a new file before the current one expires, and install it the same way:

- **Uploaded file:** upload the new one.
- **Configured file:** change the value where you set it, then restart: recreate the Docker container with the same
  data volume, run `helm upgrade` with the new values, or update the existing Secret and run `kubectl rollout restart`.
  Each pod uses the file it started with until it restarts.

#### Invalid license files {#invalid-license-file}

If Obot can't verify a license file, for example a damaged copy or a file made for another Obot release, it
runs without a license, logs `license file rejected` with the reason, and shows the reason to administrators on the
**License** page. Install a valid file: fix the configured value and restart, or upload a new file.

A release without license file support ignores an uploaded file, and reads `OBOT_SERVER_LICENSE_FILE` and
`OBOT_SERVER_AIRGAP` as unknown settings.
