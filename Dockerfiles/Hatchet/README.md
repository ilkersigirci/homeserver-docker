# Hatchet

Builds the pinned official Hatchet release with generic OIDC login, based on
[hatchet-dev/hatchet#4176](https://github.com/hatchet-dev/hatchet/pull/4176).
`oidc.patch` adds the provider configuration, login button, handlers, and tests.

We prioritize Hatchet compatibility and a small patch over custom identity and
session hardening. Accounts are matched by email, not `(issuer, subject)`;
tokens are encrypted in native `UserOAuth`, and login does not rotate the
session ID. When OIDC first verifies an existing account's email, Hatchet clears
that account's password and existing sessions. This avoids custom tables,
migrations, queries, and shared-session changes.

Protocol handling uses `go-oidc` and `golang.org/x/oauth2` for discovery, ID-token
verification, and PKCE S256. The handlers check the nonce and UserInfo subject,
keep email and verification claims paired, and expire login attempts after five
minutes. Flow data lives in Hatchet's existing session; starting another login
replaces the pending attempt. The OIDC routes use Hatchet's rate limiter.

## Configuration

Set `SERVER_AUTH_OIDC_ENABLED`, `SERVER_AUTH_OIDC_CLIENT_ID`,
`SERVER_AUTH_OIDC_CLIENT_SECRET`, and `SERVER_AUTH_OIDC_ISSUER_URL`.
Scopes default to `openid profile email`. Register this redirect URI:

```text
${SERVER_URL}/api/v1/users/oidc/callback
```

The provider must return an email in the ID token or a subject-matched UserInfo
response. New users without verified email remain subject to Hatchet's
email-verification gate. Matching an existing account requires
`email_verified: true` or an explicit `SERVER_AUTH_SET_EMAIL_VERIFIED` trust
setting. Configure an issuer trusted to assert account email addresses.

Prefer installing the issuer's CA in the Lite or API container. In an isolated
environment, `SERVER_AUTH_OIDC_SKIP_TLS_VERIFY=true` skips TLS verification for
OIDC requests only. Anyone able to intercept discovery or signing key requests
could impersonate the issuer.

The repository deployment is OIDC-only, with a secure cookie scoped to the
Hatchet hostname.

## Durable Streams

`SERVER_DEFAULT_TENANT_ENTITLEMENT_DURABLE_STREAMS` applies only to tenants
created after it is set. Hatchet has no API for changing an existing tenant's
entitlements, so grant them in the database. Publishing is otherwise rejected
with `PERMISSION_DENIED`:

```sql
INSERT INTO tenant_entitlement (tenant_id, durable_streams)
SELECT id, TRUE FROM "Tenant" WHERE slug <> 'internal'
ON CONFLICT (tenant_id) DO UPDATE SET durable_streams = TRUE, updated_at = NOW();
```

Entitlement reads are cached for five minutes; restart Hatchet to apply the
change immediately.

## Images

One patched source build publishes each upstream image the patch changes:

| Target | Image | Replaces upstream |
| --- | --- | --- |
| `lite` (default) | `homeserver-hatchet` | `hatchet-lite` |
| `api` | `homeserver-hatchet-api` | `hatchet-api` |
| `frontend` | `homeserver-hatchet-frontend` | `hatchet-frontend` |

The API and frontend images keep the upstream paths, ports, and effective
default commands. Use the upstream engine, admin, and migrate images: the patch adds no
migrations, and those binaries ignore the OIDC settings.

### Compose

`apps/hatchet.yml` runs Hatchet Lite. `apps/hatchet-stack.yml` follows the
upstream Compose layout, but runs the API and frontend separately instead of the
dashboard image, uses Postgres as the message queue, and has Traefik route `/api`
to the API. Both files use the same database and generated config; include only
one per host. When switching, remove the old containers, for example with
`up -d --remove-orphans`, so their Traefik routers do not conflict.

### Helm

For the `hatchet-stack` or `hatchet-ha` chart, replace only the patched
repositories. The published tag must match the chart's Hatchet release.

```yaml
api:
  image:
    repository: ghcr.io/ilkersigirci/homeserver-hatchet-api
frontend:
  image:
    repository: ghcr.io/ilkersigirci/homeserver-hatchet-frontend
sharedConfig:
  serverAuthBasicAuthEnabled: "f"
  serverAuthSetEmailVerified: "f"
  env:
    SERVER_AUTH_OIDC_ENABLED: "t"
    SERVER_AUTH_OIDC_CLIENT_ID: <client-id>
    SERVER_AUTH_OIDC_CLIENT_SECRET: <client-secret>
    SERVER_AUTH_OIDC_ISSUER_URL: <issuer-url>
```

Each subchart reads its own `sharedConfig.image.tag`. To pin a digest, set
`sharedConfig.image.tag: ""` and `image.tag: <tag>@sha256:<digest>` under `api`
and `frontend`.

The API performs OIDC discovery at startup, so its pods must reach the issuer.

## Updating and Validation

`IMAGE_VERSION` selects the official release and published tag;
`UPSTREAM_COMMIT` pins its peeled commit. The build verifies
`base-sources.sha256`, applies the patch with zero fuzz, refreshes frontend
snippets, runs focused tests, and builds every image from that source.

For an update:

1. Update the release tag and peeled commit in `Dockerfile`. Match the Go image
    to upstream's `build/package/servers.dockerfile` and the Node image to its
    `lite.dockerfile`.
2. Rebase `oidc.patch` onto that release. Regenerate the OpenAPI server with
    `hack/oas/generate-server.sh` if the contract changes.
3. Refresh `base-sources.sha256` for existing upstream files touched by the patch.
4. Build each target and run the PostgreSQL authentication tests.

The image workflow runs the tagged integration tests, including PKCE code
exchange, nonce validation, flow expiry, replay rejection, native account
provisioning, and credential cleanup on first email verification. Publishing
requires those tests to pass.

Keep Compose references on their published `tag@digest` until the rebuilt images
are published and Renovate resolves the new digests. Remove the patch when an
official release provides equivalent OIDC support.
