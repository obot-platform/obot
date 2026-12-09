# 2026-12-08: Restore access with signed, single-use support recovery grants

- **Status:** Accepted
- **Date:** 2026-12-08
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/sensitive-issues#101](https://github.com/obot-platform/sensitive-issues/issues/101): restore access after an SSO lockout.

## Context

An Obot Cloud customer lost access to their installation after saving invalid OneLogin settings. Obot serves sign-ins from one configured auth provider, and a change to it takes effect immediately. Once it broke, nobody could sign in and no session remained to fix it. The other way in, the bootstrap token, needs infrastructure access and a restart, and it's a shared, reusable, full-admin credential. Restoring access took invasive manual work.

Support needs a recovery path with these properties:

- it restores access for the admin of one installation;
- it's time-limited and auditable;
- it doesn't ask for identity-provider secrets or take over an existing account;
- it leaves nothing armed afterward.

[2026-08-14](./2026-08-14-provisioned-owner-and-provider-switch.md) rules out deployment configuration as account recovery, and [2026-11-02](./2026-11-02-remove-email-identity-linking-and-env-roles.md) rules out signing in as an existing user through another identity.

## Decision

Support signs a short-lived **recovery grant** for one installation and sends it as a link. The installation verifies the grant with public keys it's configured to trust, exchanges it once for a one-hour **recovery session**, and confines that session to repairing sign-in.

### The flow, as the admin sees it

1. The admin reports the lockout. Support issues a grant for the admin's email and sends the link to the installation's contact.
2. The admin opens the link. The page exchanges it right away and lands on the auth providers view, signed in as a recovery user. A banner names the email and offers Finish recovery. Nothing else in the app is reachable.
3. The admin repairs sign-in in one of three ways:
   - fix the configured provider in place, for example by entering a new client secret;
   - switch to another provider, where whoever verifies the new provider becomes Owner, as in any switch;
   - reset a Local account's password, when Local is the configured provider.
4. The session ends when the admin clicks Finish recovery, when the switch takes effect, or after an hour. The admin then signs in normally.
5. For the next 14 days, Owners, Admins and Auditors see a banner saying that support recovery was used, as whom, by whom and why.

### Configuration

`OBOT_SERVER_RECOVERY_PUBLIC_KEYS` turns support recovery on. It's a comma-separated list of public keys, each a base64-encoded DER SubjectPublicKeyInfo for ML-DSA-44 or Ed25519. Obot parses the list at startup, only when authentication is enabled. A key that doesn't parse, or is for another algorithm, fails startup.

Without keys, support recovery doesn't exist. Obot registers none of the `/api/recovery/` routes and doesn't add the recovery authenticator. `GET /api/version` reports `recoveryEnabled: false`, so the UI doesn't ask for the notice.

### The grant

A grant is a JWT in JWS compact serialization: three base64url segments, `header.claims.signature`. Obot reads the header's `alg` to choose how to verify the signature, and accepts only `ML-DSA-44` and `EdDSA`. Any other value, including `none` and the HMAC algorithms, is refused before any signature check, so a public key can never be used as an HMAC secret. Grants need no `kid`: Obot tries each trusted key, and a key verifies only grants for its own algorithm.

A grant whose signature verifies must also pass these claim rules:

| Claim | Rule |
| --- | --- |
| `aud` | Exactly one value, equal to Obot's server URL, such as `https://obot.example.com`. A grant works for one installation only. |
| `sub` | The email to sign in as. Obot normalizes it as sign-in normalizes emails. |
| `act.sub` | The operator who issued the grant, as an [RFC 8693](https://www.rfc-editor.org/rfc/rfc8693#section-4.1) actor claim. |
| `jti` | Required. Obot exchanges each `jti` once. |
| `iat` | Required, and not in the future. |
| `exp` | Required, in the future, and at most 24 hours after `iat`. |
| `reason` | Optional free text, such as a ticket. |

Trust comes from the key that verifies the grant, so there's no `iss` check. A grant may be at most 8 KiB. An ML-DSA-44 grant is under 4 KB, most of it signature.

### The link and the exchange

Support sends `<server URL>/recover#<grant>`. As with initial-owner activation, the grant rides in the URL fragment. Browsers don't send fragments in requests, so the grant stays out of server, proxy and referrer logs. The `/recover` page reads the fragment, strips it from the address bar and the history entry, and posts `{"grant": "<grant>"}` to `POST /api/recovery/exchange`.

Authorization lets every caller reach that route, anonymous or signed in, as it does the bootstrap and Local activation sign-ins. The locked-out admin can't sign in, so the grant is the only credential. A recovery session may call it too, so a newer link works in the middle of a session.

The admin's browser often still holds a session that the broken provider can't read, or one that must change its password. Neither blocks the link. When sign-in fails, Obot treats `/recover`, its assets and the exchange as anonymous rather than refusing them, and a session that must change its password may still reach them.

The exchange decodes the JWS, verifies its signature and applies the claim rules above. It then generates a session token of 32 random bytes and, in one database transaction:

1. **Records the grant.** It inserts the grant's claims, the caller's IP and the exchange time into `recovery_grants`. A unique index on `jti` fails the insert if the grant was already exchanged.
2. **Replaces the session.** It upserts the single `recovery_sessions` row with the token's SHA-256 hash, the new grant row's ID and an expiry one hour from now.
3. **Checks for a newer grant.** It counts the recorded grants with a later `iat`, and fails if there are any.

Any failure rolls back the whole transaction, so a refused grant leaves the live session as it was. On success, the response sets the session cookie and has no body. Every refusal, from a malformed body to a replayed grant or a database error, gets the same 403 with no reason. The server log records why, with the caller's IP.

### What's stored, and what it guarantees

`recovery_grants` holds one row per exchanged grant: `jti`, `aud`, `sub`, `act`, `reason`, `iat`, `exp`, the caller's IP and the exchange time. The signed grant itself is never stored. When an encryption provider is configured, `sub`, `act` and `reason` are encrypted as users' personal data is, bound to the grant's `jti`.

`recovery_sessions` holds at most one row, with a fixed ID. The row has the token's hash, the ID of the grant that started the session, and the session's expiry. The raw token exists only in the browser's cookie. The grant ID isn't a foreign key, since SQLite doesn't enforce them, and cleanup covers a grant that's gone.

That layout gives these guarantees:

- **Single use.** A grant's row outlives the grant: cleanup deletes it only after `exp`, when the claim rules refuse the grant anyway. For its whole life, a grant is refused either as already exchanged or as expired. A replay fails at step 1, and two concurrent exchanges of one grant can't both insert its `jti`.
- **One session.** The fixed row ID allows one session per installation. Each exchange overwrites the token hash, so the previous token stops matching and its session ends.
- **Newer wins.** Step 3 refuses a grant issued before one already exchanged, so an old link can't be used after a newer one or take the session back. Cleanup always keeps the grant issued last, so this holds after that grant expires. Grants with the same `iat` don't supersede each other.
- **Serialized exchanges.** Writing the session row in step 2 locks it until commit, so step 3 holds when exchanges overlap. On PostgreSQL, a later exchange waits on that write, even when the row doesn't exist yet, and its check then sees the grant that committed ahead of it. On SQLite, the first write in step 1 holds the database's write lock for the whole transaction, so exchanges run one at a time. An exchange that can't get the lock fails, which refuses its grant rather than letting an older one win.

### The session cookie

The exchange sets the token in `obot_recovery_session`, or `__Host-obot_recovery_session` when the server URL is https. The cookie is HttpOnly and SameSite=Strict, has `Path=/` and no `Domain`, is `Secure` over https, and expires with the session. Obot reads only the name that matches its scheme, so a cookie planted under the other name is ignored.

The recovery cookie is separate from `obot_access_token`, because a switch's verification sign-in overwrites that cookie and the recovery session must survive it. The cross-origin guard counts the recovery cookie as an Obot cookie, so it rejects a state-changing request that carries it from another origin. SameSite=Strict alone doesn't stop a sibling host on the same site.

### Authentication

Obot authenticates a request by trying a chain of authenticators in order until one recognizes it. A new recovery authenticator sits ahead of every way a user signs in: the configured provider's session, API keys and tokens, the bootstrap token and anonymous access. Only the SCIM and tunnel authenticators run before it, and they take machine credentials on their own routes. It also sits outside the user decorator, the step that gives a signed-in user their role groups.

For each request, the recovery authenticator:

1. declines OAuth redirect callbacks under `/api/oauth/redirect/`, for the reason below;
2. reads the recovery cookie, and declines if there's none;
3. hashes the token and looks up the session row with that hash and an expiry in the future, along with its grant. It declines if there's no such row, because the session expired, was signed out or was replaced;
4. ensures the recovery user for the grant's `sub`, creating it on first use;
5. returns that user as the principal, with no groups, `auth_provider_name` set to `obot-recovery`, and no provider namespace.

When it declines, the rest of the chain runs as before. When the lookup itself fails, the request fails rather than falling through to another identity.

Running first means recovery works while the configured provider fails every request, for example when its daemon can't start. It also means the recovery session wins over any other sign-in in the same browser. The exception is the callback that completes a switch's verification sign-in. There the recovery authenticator declines, so the request authenticates as the staged provider's identity, and that identity is recorded as the switch's verifier, who becomes Owner.

The admission check, which wraps the whole chain, still applies. It refuses a disabled recovery user and clears the recovery cookie along with the session cookie. While billing restricts the installation, admission lets the session through, as it does Owners and Admins.

### The recovery user

Each recovered email gets one recovery user. It's a Basic user whose identity comes from the `obot-recovery` provider, with the username `obot-recovery:<email>`. Obot skips a registry auth provider with that name, so no real provider's users can pass as recovery users. It's separate from the person's own account, later recoveries of the same email reuse it, and it doesn't count toward the user limit. The audit log attributes the session's requests to it, and user listings report its provider as `obot-recovery` so the UI can label it.

### Authorization

The authorizer recognizes a recovery principal by `auth_provider_name` `obot-recovery` with no namespace. No real provider produces that, since every one sets a namespace. The check comes right after agents and before any user, role, group or open-to-everyone rule. A recovery principal is allowed UI pages and only the routes on a dedicated allowlist:

- **The UI shell:** `GET /api/me`, `/api/version`, `/api/license`, `/api/app-preferences`, `/api/image/{id}` and `/api/bootstrap`.
- **Fixing the configured provider:** listing and reading auth providers and their configuration, and configuring one. Revealing stored secrets isn't allowed, so the session re-enters secrets rather than reading them.
- **Switching providers:** staging, unstaging, verifying and activating, plus `/api/oauth/start/` and `/oauth2/` for the staged provider's sign-in. Deconfiguring isn't allowed, so the session can't leave no provider configured, and neither is cleaning up group data left by the old provider.
- **Recovery itself:** `POST /api/recovery/exchange` and `POST /api/recovery/sign-out`.
- **Local passwords:** listing Local accounts and resetting one's password.

Handlers narrow the allowlist further. The Local routes refuse the session unless Local is the configured provider. A reset by the session may target Owner and Auditor accounts, as an Owner's may, and always forces a password change at the next sign-in, whatever the request asks. The auth providers list shows the session a pending switch and SCIM setup, as it shows admins.

### Ending

The session ends at the first of these:

- **Expiry.** The lookup requires an expiry in the future, so the session stops authenticating after its hour. The hour starts at the exchange, whatever the grant's `exp`.
- **Finish recovery.** `POST /api/recovery/sign-out` deletes the session row only if its hash matches the caller's token, then clears the cookie, so a stale tab can't end a newer session. Every caller may reach the route, so a browser whose session already expired can still clear its cookie. The UI then signs the browser out at `/oauth2/sign_out`, which ends any other sign-in too.
- **A newer exchange,** which overwrites the row.
- **A provider switch taking effect.** The reconcile that activates the staged provider deletes the row as its last step. A switch that fails keeps the session, and a retry deletes it.

Removing the keys and restarting stops Obot from honoring the session, since the authenticator and routes are gone, but leaves the row. Re-adding the keys within the hour brings the session back.

### Cleanup

The leader runs a cleanup when it's elected and every hour after. It deletes:

- grants past their `exp`, except the one issued last, which step 3 and the notice still read;
- the session row, once it has expired or its grant row is gone.

### Visibility

`GET /api/recovery/notice` returns the grant issued last, if it was exchanged within the last 14 days: when it was exchanged, `sub`, `act` and `reason`. Otherwise it returns `{}`. Owners, Admins and Auditors may read it, and the UI shows it as a banner on every page. Dismissing the banner stores the exchange time in the browser, so it stays hidden until a later exchange.

### UI

The UI recognizes a recovery session because `GET /api/me` reports `currentAuthProvider` as `obot-recovery`. It redirects every page to the auth providers view, except `/recover` and Local's sign-in page, which a switch to Local passes through. It hides the sidebar and account menu, shows only the controls the session may use, and skips loads the server would refuse. A banner names the email and offers Finish recovery.

### Verification fallback

Separately, verifying a provider switch now falls back to the staged provider whenever the configured provider fails, not only when it rejects the session as invalid. Before, a configured provider that couldn't start failed the request first, so a switch away from a broken provider could never be verified. This applies to every installation, with or without recovery keys.

## Rationale

**Signed grants** need no inbound path into the installation, work immediately and expire on their own. The only standing configuration is public keys, which aren't secret, so deployment configuration doesn't become account recovery. The alternatives were worse:

- A push API from Obot Cloud's provisioner would need a credential and a network path into every installation.
- Delivering a secret through deployment configuration would take a deploy and a restart, and leave a secret that Obot must remember as spent.

**Two algorithms.** A grant can make its holder Owner, and an installation may trust a key for years. Public keys sit in deployment configuration, so they aren't secret. A future quantum computer could derive an Ed25519 private key from its public key and sign grants with it, but not an ML-DSA one. ML-DSA-44 is the smallest ML-DSA parameter set, which keeps a link under 4 KB. Obot Cloud's provisioner signs with an Ed25519 key in Cloud KMS today, so Obot accepts that too. An issuer moves to ML-DSA-44 by adding its public key beside the old one, with no Obot release. Another algorithm is one more entry in Obot's list.

**`EdDSA`, not `Ed25519`.** JWS names Ed25519 `EdDSA`. A newer IETF spec deprecates that name for the fully specified `Ed25519`, but the JWT library supports only `EdDSA`, so issuers must use it. `ML-DSA-44` is the name from the IETF draft for ML-DSA in JOSE.

**The same 403 for every refusal.** A caller probing links learns nothing about which check failed. Support reads the reason from the server log.

**An authenticator, not an auth provider.** Recovery could be a built-in auth provider, served on loopback like Local, with its own sign-in and sign-out routing. An authenticator at the front of the chain does the same job without a provider daemon or provider routing. "The configured provider" keeps meaning one thing.

**A separate recovery user.** A provider switch needs a real user to start it, and the audit log needs a user to attribute requests to. Signing in as the person's own account would break one identity per user. Keeping Local enabled beside the real provider would leave a standing credential.

**An allowlist keyed on the session, not a role.** Checking the principal before any role or group rule fails closed. No role mapping, group or public route can widen what the session reaches, and a route added later stays refused until someone adds it to the list.

**One session at a time.** One row, overwritten by each exchange, makes the live session unambiguous and lets a newer link supersede older ones without a session list. Recording every exchanged grant gives replay protection, the newer-grant check and the notice from one table.

**Fewer ways to end it.** Ending the session when an Owner signs in through the configured provider would need an extra marker cookie, because Obot can't see who signs in while a provider's response passes through. The one-hour cap already bounds the session. An in-app off switch isn't needed either: the keys are the switch.

**Local stays narrow.** The issue rules out user management. Resetting a password is enough to repair Local while it serves sign-ins, and the forced change means support never knows the final password.

## Consequences

**Takeover risk.** Anyone holding a valid link can stage an identity provider they control, verify it, and become Owner. The fixed email, short lifetime, single use, attribution and banner make that hard and visible, not impossible. Most of the risk sits with the issuer. It must:

- keep signing keys in a KMS;
- record who issues each link;
- send links only to a verified contact;
- rotate keys by adding the new public key before removing the old one.

**Link scanners.** The page exchanges the grant as it loads, so a scanner that runs the page's script uses up the link. Support then issues a new one.

**Dependency.** ML-DSA needs an unreleased golang-jwt commit until a release includes it.

## References

- [Support recovery documentation](../docs/docs/security/support-recovery.md)
- [2026-08-14: Provision the first owner and prove a replacement auth provider](./2026-08-14-provisioned-owner-and-provider-switch.md)
