---
title: "Support recovery links"
description: Restore sign-in with a signed, single-use recovery link when the configured auth provider is broken.
---

Support recovery restores sign-in when the configured [auth provider](../configuration/auth-providers.md) is broken and nobody can sign in, for example after a client secret expires, an issuer URL is mistyped, or the identity provider's app is deleted. The installation's operator, such as Obot support, sends an administrator a recovery link. The link signs the administrator in for up to one hour, with access only to the auth provider settings, so they can fix the provider or switch to another one.

The operator signs each link with a private key, and Obot accepts a link only if one of its configured public keys verifies it. Support recovery is off until you configure a key.

## Turn on support recovery {#turn-on-or-off}

Support recovery requires [authentication](../configuration/server-configuration.md#obot_server_enable_authentication) to be enabled.

1. Get the public key from your installation's operator.
2. Set [`OBOT_SERVER_RECOVERY_PUBLIC_KEYS`](../configuration/server-configuration.md#obot_server_recovery_public_keys) to the key. Separate several keys with commas.
3. Restart Obot. Obot doesn't start if a key is invalid.
4. Give the operator Obot's URL: the value of [`OBOT_SERVER_HOSTNAME`](../configuration/server-configuration.md#obot_server_hostname) with its scheme, such as `https://obot.example.com`. A link works only for the URL it names.

To turn support recovery off, remove `OBOT_SERVER_RECOVERY_PUBLIC_KEYS` and restart Obot. Obot then refuses every recovery link and any recovery session, and stops showing the [recovery notice](#what-administrators-see). It can't be turned off from the Obot UI.

## Recover sign-in {#opening-a-link}

1. Open the recovery link. Obot signs you in as a recovery user for the email the link names and opens **Identity & Access > Auth Providers**. A banner shows the email and a **Finish recovery** button.
2. Repair sign-in in one of these ways:
   - Open the active provider and correct its settings. Saved secrets aren't shown, so enter all of them again.
   - [Switch to another auth provider](../configuration/auth-providers.md#switching-between-auth-providers), as an Owner would. The account you sign in with to verify the new provider becomes Owner.
   - If Local is the active provider, open it and click **Reset password** for the account you need. The account must choose a new password at its next sign-in.
3. In a private window, check that you can sign in.
4. Click **Finish recovery**.

If the link is invalid, expired, or already used, the page says so. Ask the operator for a new link.

The recovery user is a separate user from any account with the same email, and it doesn't count toward your license's user limit.

## What a recovery session can do {#what-a-session-can-do}

A recovery session can use only the auth provider settings. It can:

- Edit the active auth provider.
- Switch to another auth provider.
- Reset the password of any Local account, including Owners, while Local is the active provider.

It can't:

- Deconfigure an auth provider.
- Create or delete Local users. To switch to Local, you need an existing Local account whose password you know.
- Use any other part of Obot.

## When a recovery session ends {#when-the-session-ends}

A recovery session ends when the first of these happens:

- An hour has passed since the link was opened.
- You click **Finish recovery**. This also signs the browser out of Obot.
- Someone opens a newer recovery link. Only one recovery session is open at a time.
- A switch to another auth provider completes. The page reloads, and you stay signed in as the account that verified the new provider.

A link works only once, so further repairs need a new link.

## What administrators see {#what-administrators-see}

Every use of a recovery link is visible to administrators:

- **Recovery notice.** For 14 days after a link is used, Owners, Admins, and Auditors see a banner saying when it was used, which email it signed in as, who issued it, and why. Dismissing the banner hides it in that browser until another link is used.
- **Users.** Recovery users have a **Support recovery** badge in **Identity & Access > Users**.
- **Audit log.** When [audit logging](../configuration/server-configuration.md#obot_server_audit_logs_mode) is on, the session's requests are recorded as the recovery user's, with their source IP.

When an [encryption provider](./credentials.md#overview-encrypted-resources-and-fields) is configured, Obot encrypts the email, operator, and reason that it records for each link.

## Security considerations {#security}

:::warning
Anyone with a valid recovery link can switch Obot to an identity provider they control and become an Owner. Configure only public keys from an operator whose process for issuing links you trust.
:::

Recovery links are limited in these ways:

- **One installation and one email.** A link names both, and works nowhere else.
- **Short-lived.** A link expires within 24 hours, and the session it opens lasts at most an hour.
- **Single use.** A link works once, and using it invalidates every link issued before it.
- **Kept out of logs.** The link carries its grant after `#`, which browsers don't send to servers, and the recovery page removes it from the address bar.

## Issue recovery links {#issue-links}

This section is for the operator who holds the private key.

### Create a key pair {#keys}

Use an Ed25519 or ML-DSA-44 key pair, and keep the private key in a key management service. The installation needs the public key as one line of base64-encoded DER, which is the body of its PEM `PUBLIC KEY` block.

To create a test key pair with OpenSSL 3.0 or later (3.5 or later for ML-DSA-44; macOS's built-in LibreSSL doesn't work):

```bash
openssl genpkey -algorithm ed25519 -out private.pem   # or ML-DSA-44
openssl pkey -in private.pem -pubout -out public.pem
openssl pkey -pubin -in public.pem -outform DER | base64 | tr -d '\n'
```

To rotate a key, add the new public key to `OBOT_SERVER_RECOVERY_PUBLIC_KEYS`, start signing with the new private key, and then remove the old public key. Each change takes effect when Obot restarts.

### Grant format {#grants}

A recovery link carries a grant: a JWT in JWS compact serialization, at most 8 KiB. Set the header's `alg` to `ML-DSA-44` for an ML-DSA-44 key, or `EdDSA` for an Ed25519 key. Obot refuses the newer `Ed25519` algorithm name. Sign Ed25519 in pure mode, not Ed25519ph, and ML-DSA-44 with an empty context.

| Claim | Description |
|---|---|
| `aud` | Obot's URL, as the only audience. It must match `OBOT_SERVER_HOSTNAME` exactly, including its scheme, such as `https://obot.example.com`. If the variable has no scheme, Obot adds `http://` for `localhost` and `127.0.0.1` and `https://` for anything else. If the variable isn't set, the URL is `http://localhost:<port>`. |
| `sub` | The email to sign in as. |
| `act` | The operator who issued the link, as `{"sub": "<operator>"}`. |
| `jti` | A unique ID for each link, such as a UUID. |
| `iat` | When the grant was issued, in Unix seconds. Obot refuses a grant issued in the future by its own clock and allows no clock skew, so set `iat` a minute early. |
| `exp` | When the grant expires, in Unix seconds, at most 24 hours after `iat`. |
| `reason` | Optional. Why the link was issued, such as a ticket number. |

For example, as `claims.json`:

```json
{
  "aud": "https://obot.example.com",
  "sub": "admin@example.com",
  "act": {"sub": "support@operator.example"},
  "jti": "0f8b6c2e-8e0a-4c1b-9d55-3b1f2a7c9e41",
  "iat": 1796688000,
  "exp": 1796691600,
  "reason": "Ticket 1234: expired Entra client secret"
}
```

### Sign a link {#links}

A recovery link is Obot's URL followed by `/recover#` and the grant. To sign one with the test key, first set `iat` and `exp` in `claims.json` (`date +%s` prints the current time), then run:

```bash
b64url() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }
header=$(printf '{"alg":"EdDSA"}' | b64url)            # or ML-DSA-44
payload=$(b64url < claims.json)
printf '%s.%s' "$header" "$payload" > signing-input
sig=$(openssl pkeyutl -sign -rawin -inkey private.pem -in signing-input | b64url)
echo "https://obot.example.com/recover#$header.$payload.$sig"
```

When you send links:

- Send a link only to a verified contact for the installation.
- The recovery page uses the link as soon as it loads, so a link scanner that runs page scripts can use it up. If that happens, issue a new link.
- The page shows the same error for every refused link. To find out why a link was refused, search the installation's server log for `Refused a support recovery grant`, or `Failed to exchange a support recovery grant` for a server error. If neither appears, support recovery isn't turned on.
