# LiteLLM Authentication and User Policy

How this image authenticates OIDC access tokens, Admin UI SSO logins, and
virtual keys against one PostgreSQL-backed policy and model catalog. Image
contents, upstream workarounds, and upgrades are in [README.md](README.md).

## Identity model

| Caller | Credential | LiteLLM identity |
| --- | --- | --- |
| App holding the user's token | OIDC access token for the LiteLLM API resource | Internal User `sub` |
| Person using Langflow, a CLI, or an SDK | Virtual key owned by that Internal User | Internal User `sub` (`key.user_id`) |
| Backend service without a user | Its own virtual key | Key; optional native end-user tracking |
| Administrator | Master key or Admin UI SSO session | `proxy_admin` |

The Internal User is the policy scope for humans: allowed models,
`max_budget`, `budget_duration`, TPM/RPM, and spend. A person's OIDC token and
[personal keys](#personal-virtual-keys) share it, so spend from apps,
Langflow, and scripts aggregates on one record.

## OAuth 2.0 resource server

LiteLLM's native [JWT auth](https://docs.litellm.ai/docs/proxy/token_auth)
(`enable_jwt_auth`, [`config.yaml`](../../configs/litellm/config.yaml))
validates the stack's [access tokens](../../docs/AI_GATEWAY.md#access-tokens)
locally: the JWKS signature (asymmetric algorithms only) and the exact issuer
and audience. [`jwt-auth.patch`](patches/permanent/jwt-auth.patch)
adds the `typ: at+jwt` header check, which rejects ID tokens, and the
[`access_token.py`](src/access_token.py) `custom_validate` hook requires `exp`,
a non-empty `sub`, and the `llm:invoke` permission in the space-delimited
`scope` claim. The verified `sub` selects the Internal User. The issuer is
fixed by configuration, so `sub` alone identifies the human
([OIDC claim stability](https://openid.net/specs/openid-connect-core-1_0.html#ClaimStability));
`user_email_jwt_field` stays unset so users are never joined by email.

```yaml
JWT_PUBLIC_KEY_URL: https://pocketid.$BASE_DOMAINNAME/.well-known/openid-configuration
JWT_ISSUER: https://pocketid.$BASE_DOMAINNAME
JWT_AUDIENCE: https://llm.$BASE_DOMAINNAME
```

`JWT_PUBLIC_KEY_URL` is the issuer's
[OIDC Discovery](https://openid.net/specs/openid-connect-discovery-1_0.html)
document, from which LiteLLM reads the `jwks_uri` signing keys, so it is always
`<issuer>/.well-known/openid-configuration`, whatever the provider.

The feature lives in MIT-licensed code outside `litellm/enterprise/`, behind
license gates in the Rust auth planner that picks JWT auth for a request and in
the MCP check that identifies the caller behind a bearer sent to
`delegate_auth_to_upstream` servers. The patch
removes both gates and keeps every token acting as its Internal User:

- `/v1/models` and `/model/info` list the user's own models; upstream enforces
  them on calls but lists only key and team models.
- Upstream's single-team fallback is skipped. It would replace the models and
  personal budget of a user with exactly one team by that team's, so adding a
  user to a team for MCP grants would change their model policy.
- On MCP routes the user is admitted as LiteLLM admits its own MCP logins
  (`MCPRequestHandler.reload_admitted_user`). Users reach `allow_all_keys`
  servers plus the servers the Admin UI grants to them and to every team they
  belong to; an administrator gets LiteLLM's admin view.

LiteLLM treats any three-part bearer token as a JWT, so master and virtual
keys keep native authentication.

`enforce_rbac` with `role_permissions` limits every token to
`openai_routes + model_info_routes + mcp_inference_routes` plus model
retrieval (`/v1/models/*`, `/models/*`; the latter also matches the Google
GenAI-style `/models/{model}:generateContent` routes, still model-checked).
Users can invoke models, read model metadata, and list and call MCP tools, but
cannot manage keys, users, models, or MCP servers. `admin_allowed_routes: []`
disables LiteLLM's built-in `litellm_proxy_admin` token scope, so no token
reaches management routes. Following [RFC 9700](https://www.rfc-editor.org/rfc/rfc9700.html#section-2.3),
the audience and scope restrict what a token may do, and the user's own
entitlements apply within that. The route limit follows the token, so a
`proxy_admin` user's token is still route-limited, while the admin keeps
unrestricted models and budget on those routes, as with LiteLLM's own logins.
That admin role is the one stored in LiteLLM, not re-read from the token, so
demoting someone in the provider takes effect once their LiteLLM role changes.

LiteLLM's common checks enforce the user's models, budgets, and rate limits
for tokens as for keys, and its router skips a client-supplied fallback the
user may not call. Two [temporary patches](README.md#temporary-upstream-workarounds)
close upstream gaps in that enforcement. `end_user_id_jwt_field: sub` pins the
OpenAI `user` field to the same subject.

Traefik adds no authentication in front of LiteLLM. Validation is local: a
revoked token stays valid until `exp`. The discovery document and the keys
are each cached for `public_key_ttl` (600 s). If a refetch fails at the
network level (connection or TLS error), the last fetched copy stays usable
for `public_key_stale_ttl` (3600 s), and without one requests fail with 503.
An HTTP error response, such as Traefik's 502 while PocketID is down, gets no
grace period: tokens fail with 401 once the cache expires. LiteLLM refetches
keys when that cache expires, not on an unknown `kid` as
[OIDC Core](https://openid.net/specs/openid-connect-core-1_0.html#RotateSigKeys)
describes. PocketID rotates its signing key only through `pocket-id
key-rotate`, which replaces it at once, so restart LiteLLM after a rotation;
each gateway and backend process caches the keys separately.
There is no clock leeway, so keep hosts on NTP: a provider clock ahead of
LiteLLM's rejects fresh tokens (`iat`).

The JWKS client follows LiteLLM's native TLS settings
([`jwt-jwks-ssl.patch`](patches/temporary/jwt-jwks-ssl.patch)). To trust a
private CA (for example, a self-hosted Keycloak), mount a PEM bundle
containing the public roots plus that CA and set `SSL_CERT_FILE` to its path.
As a last resort, set `LITELLM_SSL_VERIFY=false` in the host's `.env`; Compose
passes it as LiteLLM's native `SSL_VERIFY` environment variable, which
disables certificate checks for all LiteLLM outbound requests, including LLM
providers and the JWKS fetch. JWT signature and claim checks still apply. The
JWKS client is built at startup, before `config.yaml` loads, so it reads the
environment variable, not `litellm_settings.ssl_verify`.

## Admin UI SSO

The Admin UI uses LiteLLM's native generic OIDC SSO with PKCE against the same
provider ([`apps/litellm.yml`](../../apps/litellm.yml)). In
[`apps/litellm-stack.yml`](../../apps/litellm-stack.yml) the backend serves SSO
and keeps the PKCE verifier in Valkey, so the callback can reach any replica.
`GENERIC_USER_ID_ATTRIBUTE: sub` resolves an SSO login and an OIDC request to
the same Internal User. `GENERIC_ROLE_MAPPINGS_GROUP_CLAIM` selects the OIDC
claim used by `GENERIC_ROLE_MAPPINGS_ROLES` to assign `proxy_admin`.
[`sso.patch`](patches/permanent/sso.patch) removes the OSS five-user SSO cap
and the SSO debug-login license gate.

## Personal virtual keys

Tools that run without the user's token, such as Langflow, use a virtual key
owned by the user's Internal User. An administrator mints it in the Admin UI
or with `/key/generate` and `user_id: <sub>`, or sets `ui_access_mode: all` so
users mint their own. LiteLLM caps every key without a team by its owner's
models (`can_user_call_model`) and `max_budget`, and records its spend on the
owner; restrictions on the key itself still apply. Native key listings follow
the key's model policy. Owners and administrators can regenerate a leaked key
in place, keeping its settings.

## Provisioning and model access

The first OIDC request (`user_id_upsert`) or Admin UI SSO login creates the
`sub`-keyed Internal User from the deployment's `default_internal_user_params`:
a role and a budget. OIDC requests update the user's email
and alias from the token's `email` and `name` claims as an SSO login does
([`jwt-user-profile.patch`](patches/permanent/jwt-user-profile.patch)): the
email follows the provider and an empty alias is filled; `sub` alone still
selects the user.

Which models a user may use comes from the user's teams when the deployment
sets `personal_key_model_access_from_teams`: the user's token and own keys get
what any of the teams allows, `/v1/models` lists the same, and a user in no
team gets nothing. Without that setting, the user's own `models` list decides,
and an empty one allows all models. Do not set `fallback_to_db_teams` with it:
`/v1/models` then lists nothing for a token.

A budget of 0 blocks every call, also to a model without a price, so give new
users a budget above it. `fail_closed_budget_enforcement` rejects requests
whose current spend cannot be verified. Spend is counted only for models with
a price; TPM/RPM are independent.

## Client contracts

- OAuth clients, such as Open WebUI, follow the stack's
  [client contract](../../docs/AI_GATEWAY.md#clients).
- A backend with no user context uses its own key. It may name an end user
  with LiteLLM's `x-litellm-end-user-id` header; LiteLLM records that end user
  natively and can budget it through `/customer/new`, but per-user model
  policy does not apply.
- A model backend that acts for the user is told who is calling by LiteLLM
  ([caller identity](README.md#caller-identity)), whether the caller used an
  access token or a key. It never receives the caller's credential, and keeps
  using its own key.
- Caller `x-` headers reach `langflow/*` deployments only, carrying a
  client's [Langflow session header](../LangflowBackend/README.md#conversation-history).
  Langflow's Responses endpoint ignores its variable-override headers.

## Files API ownership

LiteLLM supplies [authenticated file ownership headers](README.md#file-ownership).
Files API enforces access to both files and [Vector Stores](README.md#vector-stores).
It owns the upload and store catalogs and requests AuthZEN decisions.
The gateway keeps no parallel list of owners or department grants.
Files API checks system administrators through AuthZEN. A LiteLLM
`proxy_admin` flag alone grants no access to files or stores.

A model backend working for a user calls these routes with its own
administrator key. It takes the user ID from
[caller identity](README.md#caller-identity) and sends it in the
`on_behalf_of` query parameter, which the proxy
[forwards](README.md#file-extensions). Open WebUI's cross-owner re-indexing
also needs an administrator key.

Keep the gateway token private. Its holder can claim any owner. Keep
administrator service accounts in a dedicated team where only trusted
operators can create or edit keys. LiteLLM's `/key/generate` and `/key/update`
accept arbitrary `metadata.service_account_id` on a team key. Anyone who
can issue or edit a userless key there can act as the team's administrator.

## Provider notes

Provider setup is the same for every gateway
([identity providers](../../docs/AI_GATEWAY.md#identity-providers)). To switch
providers here, update `JWT_*` and the Admin UI `GENERIC_*` settings. The
switch changes every `sub`: users get new Internal Users from the defaults;
reapply any model restrictions and budgets.

## Verification

[`verify_jwt_auth.py`](tests/verify_jwt_auth.py) runs the installed auth chain
with the settings described here: token validation, native credential
fallback, profile fields, route limits, model access and listings, budgets,
and MCP grants.
The MCP principal is internal to LiteLLM, so the check resolves grants with
LiteLLM's own resolver on every build. Change it together with this document
and [`config.yaml`](../../configs/litellm/config.yaml). The
[integration tests](README.md#integration-tests) send tokens of a real issuer
through the running proxy.

[`verify_files_ownership.py`](tests/verify_files_ownership.py) checks on every
build that each file operation gives the files backend exactly the
authenticated key's user_id, team_id, and metadata, and nothing the caller sent
([file ownership](README.md#file-ownership)).
