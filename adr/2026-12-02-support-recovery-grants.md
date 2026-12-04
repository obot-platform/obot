# 2026-12-02: Restore access through signed, single-use support recovery grants

- **Status:** Accepted
- **Date:** 2026-12-02
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/sensitive-issues#101](https://github.com/obot-platform/sensitive-issues/issues/101): streamline Obot Cloud recovery after an SSO lockout.

## Context

Obot serves logins from one configured auth provider, and a change to it takes effect immediately. A provider saved with a wrong issuer, an expired client secret, or a deleted identity-provider application leaves nobody able to sign in and no session from which to correct it.

The only way back in is the bootstrap token, and it has several problems:

- It needs infrastructure access and a restart.
- It is a shared, reusable, full-admin credential.
- It is disabled entirely once an initial owner is provisioned.

In Obot Cloud, using it means staff either sign in as an administrator or hand the customer the token.

Two earlier decisions rule out the obvious fixes:

- [2026-08-14](./2026-08-14-provisioned-owner-and-provider-switch.md) says deployment configuration must never be used as account recovery after setup completes, and a completed Local owner cannot be rearmed.
- [2026-11-02](./2026-11-02-remove-email-identity-linking-and-env-roles.md) makes every identity its own user and the initial Owner grant one-shot, so recovery cannot sign in as an existing account.

The Obot Cloud provisioner has no fast path into a running environment. It can only re-render deployment configuration, which takes a commit, an apply, a sync, and a restart. It does know each environment's contact email.

## Decision

An environment may be configured with Ed25519 recovery public keys in `OBOT_SERVER_RECOVERY_PUBLIC_KEYS`: a comma-separated list of standard base64 DER SubjectPublicKeyInfo keys. Obot refuses to start when a key does not parse as Ed25519, when the value holds no key, or when keys are set with authentication disabled. Without keys, no recovery route, authenticator, or UI exists, and `/api/recovery/` answers 404 to every caller. Obot Cloud sets the keys at provisioning. The provisioner holds the private key in a KMS, from which it cannot be exported.

**Grants.** A recovery grant is a compact JWS. The verifier enforces:

| Part | Rule |
|---|---|
| `alg` | `EdDSA` only |
| `typ` header | exactly `obot-recovery+jwt` |
| `kid` header | the RFC 7638 thumbprint of a configured key; that key alone is tried |
| `aud` | a single value equal to the server URL, compared without a trailing slash |
| `sub` | the recipient's email address |
| `jti` | base64url of at least 16 bytes, at most 64 characters |
| `iat` | present, at most 60 s ahead of the server's clock |
| `nbf` | if present, at most 60 s ahead |
| `exp` | in the future, at most 24 hours after `iat` |
| `act`, `reason` | the issuing operator and the support ticket, 1 to 256 characters each |

The provisioner issues 4-hour grants and sends them only to the environment's contact on record. The link is `<ServerURL>/recover#<grant>`. The page strips the fragment and posts the grant to the anonymous `POST /api/recovery/exchange` only when the recipient clicks **Start recovery session**.

**Exchange.**

- The signature and claims are checked before any database access.
- Under a lock (a Postgres advisory lock across replicas, the in-process gate on SQLite), the exchange refuses the grant while support recovery is disabled, when its `jti` was exchanged before, or when its `iat` is earlier than that of the latest exchanged grant. It then ensures the recipient's recovery user and, in one transaction, ends every live session and stores the grant with the new session.
- Every refusal gets the same localized 403. The reason is logged with the source IP; the grant itself is never logged or stored.
- The exchange is always checked for cross-origin requests, so another site cannot plant its grant's session in a browser. The existing per-IP limit for unauthenticated requests applies; there is no dedicated rate limiter.

**Storage.** One `recovery_grants` row per exchanged grant carries the session it opened: the claims, the recovery user, the source IP, the exchange time, the hash of the session token, the session's expiry, and when it ended. A session is live while it has not ended and has not expired, so expiry needs no sweep.

**Identity.**

- A recovery session signs in as provider `obot-recovery`, with an empty namespace and `sub` as the provider user ID. Its username is `obot-recovery:<email>`, so it never collides with a provider that uses the email as the username.
- Each email maps to its own Basic user, labeled `recovery`, which does not count toward the plan's user limit. Recovery never signs in as or changes an existing user, and the recovery identity has no password.

**Session.**

- The session cookie, `obot_recovery_session`, holds 32 random bytes. It is HTTP-only, `SameSite=Strict`, `Secure` on https, and lasts an absolute hour without refresh. The server stores only its hash.
- The principal always has Basic groups, whatever the user's stored role, and carries the grant ID and the session's end.
- Authentication tries these in order:
  1. a provider-switch verification round trip: the `/oauth2/` legs authenticate as anonymous, and a staged-provider session as its identity;
  2. the recovery session;
  3. everything else.
- Verification therefore no longer depends on the configured provider answering, so a provider broken badly enough to fail every request can still be replaced. A failed verification clears its cookie. On requests outside `/oauth2/`, an error from the staged provider falls back to the configured one.
- `/recover`, its assets, and the exchange authenticate as anonymous ahead of the configured provider when the browser has no live recovery session, so a browser stuck on a broken provider's cookie can still reach them. The exchange clears that cookie.

**Authority.** A recovery session's authority comes from one allowlist, not from roles:

- `GET /api/me`, `/api/version`, `/api/license`, `/api/app-preferences`;
- `GET /api/auth-providers`, `/api/auth-providers/{id}`, `/api/auth-providers/{id}/configuration`, and `POST .../configure` to edit the serving provider in place;
- `POST` and `DELETE .../stage`, `POST .../verify`, `POST .../activate`, and `GET /api/oauth/start/{id}/{namespace}/{name}`;
- `GET /api/local-auth/users` and `POST /api/local-auth/users/{id}/password`, which the handlers allow only while Local is the configured provider and which always force a change at the next sign-in;
- `POST /api/recovery/exchange` and `POST /api/recovery/finish`;
- `/oauth2/`, the pages `/recover` and `/identity-access`, static assets, and the Vite dev paths in dev mode.

Authorization grants a recovery principal exactly the allowlist, ahead of every role rule. The server refuses everything else after the audit writer is installed: 403 for API calls, a redirect to the auth providers view for pages. The billing restriction admits recovery sessions.

The session cannot create Local accounts, so it cannot switch to Local; the UI does not offer Local as a target. As today, the identity that verifies a staged provider is granted Owner. A recovery session cannot assign any other role.

**Ending recovery.** A recovery session ends at the first of these:

- the hour running out;
- `POST /api/recovery/finish` or sign-out, which end the session named by the browser's recovery cookie whichever identity the request authenticates as, since a completed staged sign-in wins over the recovery session in that browser;
- a provider switch activating, from the controller that applies it;
- a newer grant being exchanged;
- an Owner opting out;
- an active Owner making a request authenticated through the configured provider, which runs an indexed query for live sessions on each such request.

Nothing reusable remains.

**Opt-out.** Owners can disable support recovery with `PUT /api/recovery/settings`; Owners and Admins read it with `GET`. Disabling stores the setting and ends every live session in one transaction under the exchange lock, so no exchange that already passed its check can open a session afterwards.

**Visibility.**

- The API audit log records the exchange, with its operator and reason, and tags every audited request from a recovery session, refused ones included, with the grant ID.
- `GET /api/recovery/grants` returns the grants exchanged in the last 14 days. Owners and Admins, but not read-only admins, see a banner for them showing when recovery was used, for which email, who issued it, and why. The users list marks the recovery user with a badge.
- `/api/version` reports `supportRecovery`, so the UI shows these only where the feature exists.

## Rationale

**A separate recovery identity.** It gives a working sign-in, armed only by a valid grant. Keeping Local enabled beside the real provider would cost more:

- Every reader of "the configured provider" assumes there is exactly one.
- A dormant Local owner is a standing credential.
- A Local sign-in would create a different user from the customer's real owner.

**A signed grant.** It needs no channel into the environment, works immediately, and expires on its own. The only standing configuration is a public key, which is not secret, so this does not treat deployment configuration as account recovery. The alternatives were worse:

- A push API from the provisioner would need an inbound credential and a network path into every environment.
- The bootstrap token is shared, reusable, and full-admin, and it needs a restart.

**Single use.** It suits a short session that is cheap to reissue, unlike the setup link, which must survive an interruption.

**Serialized exchange.** The `jti` key alone stops reuse, but not two different grants both passing the `iat` check and both opening sessions, nor an exchange slipping past an opt-out. Holding a lock across replicas covers all three without `SERIALIZABLE` retries.

**Delivery.** The fragment keeps the grant out of request targets and logs. Because the page posts the grant only when the recipient clicks, link scanners that fetch or render the page cannot consume it.

**Secrets.** The customer enters their own identity-provider secrets, and a recovery session cannot reveal stored ones, so support never sees them.

**Failing closed.** A Basic recovery user restricted by an allowlist fails closed. A route or handler that was not adjusted refuses the session rather than exposing Owner access. A recovery role in the role rules would fail open, since any rule written for Basic users would apply.

**No per-replica cache for the Owner check.** The query is indexed and runs only for active Owners' provider sessions, so caching would save little and would let a session opened on another replica outlive an Owner's return.

## Consequences

**Takeover risk.** Anyone holding a valid grant can take over the environment in several ways:

- stage an identity provider they control, verify it, and become Owner;
- point the serving or a staged provider at an identity provider that asserts an existing user's provider ID and email, and sign in as that user;
- while Local is configured, reset an Owner's Local password and sign in as that Owner before they do; the forced change only makes them pick another password.

The fixed recipient, short lifetime, single use, operator attribution in the audit log, and the banner make that hard and visible, but not impossible. The provisioner's issuing process carries most of that risk. "No password remains" holds for the recovery identity itself, which never has one.

**The signing key.** It can open any Cloud environment. That does not widen what Cloud operators can already reach, but the key must stay in a KMS.

**Disclosure.** Obot Cloud's documentation and terms must disclose that the operator can grant auth-repair access through a link sent to the tenant's contact.

**Provisioner responsibilities.**

- It needs per-operator authentication and audit before it can issue grants.
- It sends grants only to the contact on record. Changing that contact is a separate, verified process outside Obot.
- It owns key rotation: add the new public key, roll environments, switch signing, then remove the old key.

**Recovery users.** An Admin may change a recovery user's stored role, which has no effect. Disabling it blocks recovery for that email. Deleting it makes the next exchange for that email fail until user cleanup removes its identity.

**Owner activity ends recovery.** A support session opened while an Owner is active lasts only until that Owner's next request through the configured provider. In the recovery browser itself the recovery cookie wins, so the contact finishes recovery before signing in as themselves.

**Upkeep.** The allowlist must track changes to the auth-provider and provider-switch APIs. It denies by default, so a route it misses fails closed, and a table test runs every allowed route and representative denied ones through the allowlist, the authorizer, and the server.

**Scope.**

- Role lockout, where no Owner remains, is not covered.
- Checking the staged provider first during verification applies to every installation.
- Self-hosted installations otherwise see no change unless they configure recovery keys.

This ADR ships as `Accepted` in its implementation pull request rather than first as a `Proposed`-only pull request.

## References

- [Auth providers: Support Recovery](../docs/docs/configuration/auth-providers.md#support-recovery)
- [`OBOT_SERVER_RECOVERY_PUBLIC_KEYS`](../docs/docs/configuration/server-configuration.md#obot_server_recovery_public_keys)
- [`pkg/recovery`](../pkg/recovery): grant verification, the session authenticator, and ending sessions
- [`pkg/gateway/client/recovery.go`](../pkg/gateway/client/recovery.go): storage and the serialized exchange
- [`pkg/api/authz/recovery.go`](../pkg/api/authz/recovery.go): the allowlist
- [`pkg/api/authn/sessionchain.go`](../pkg/api/authn/sessionchain.go): the authentication order
- [`pkg/proxy/proxy.go`](../pkg/proxy/proxy.go): authentication against the configured and staged providers
