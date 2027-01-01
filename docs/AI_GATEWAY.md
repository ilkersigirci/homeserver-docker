# AI Gateway Access

## MCP for coding agents

Use **one Streamable HTTP connection** to the active AI Gateway on each
homeserver. [Sync the Vaultwarden environment](RUNNING.md#deploy-from-coding)
to populate the Docker checkout's `.env` with the host and key from the
[fleet-wide mapping](../ansible/roles/homeserver_rbw_env/defaults/main.yml).
Build the MCP URL from the host because the model API base includes `/v1`.

| Active gateway | MCP URL | Request header |
| --- | --- | --- |
| [Bifrost](https://docs.getbifrost.ai/mcp/gateway-auth) | `https://${AIGATEWAY_HOST}/mcp` | `Authorization: Bearer ${AIGATEWAY_API_KEY}` |
| [LiteLLM](https://docs.litellm.ai/docs/mcp) | `https://${AIGATEWAY_HOST}/mcp/` | `x-litellm-api-key: Bearer ${AIGATEWAY_API_KEY}` |

Register [Drive](filestash/README.md#mcp) and future upstream servers once
at the gateway. Keep their credentials and OAuth grants there. Grant each
key only the tools it needs, then refresh discovery in the agent. A shared
OAuth grant lets every allowed caller act as the same user.

Keep write approvals enabled. Tool arguments and results can contain file
contents. For sensitive files, edit the Bifrost virtual key and choose
**Content logging → Off for this key**.

### Codex and Claude Code

Install one executable header helper per user at `~/.config/aigateway/mcp-headers`.
At connection time it checks the configured host against the synced `.env`,
reads the key and returns the active gateway's header as JSON.

In each client, create a user-wide `aigateway` entry. Set `url` to the
expanded MCP URL above and use the helper's absolute path for the command.

- **Codex** uses `http_headers_helper` under `[mcp_servers.aigateway]` in `~/.codex/config.toml`.
- **Claude Code** uses `headersHelper` under `mcpServers.aigateway` in `~/.claude.json` with `type` set to `http`.

Keep the key out of both configs. After rotating it, sync the environment
and reconnect both clients.

### Tool and skill discovery

Check `tools/list` with the agent's key and use the names the gateway
returns, including any server prefix. If a connected server is missing,
check the key's grants before changing client configuration.

Load only the workflow the task needs. When the gateway advertises the
[MCP Skills extension](https://modelcontextprotocol.io/extensions/skills/overview),
use the client's skill loader. It discovers manifests with `skills/list`
or `skills/get` and verifies the selected files against the manifest.

When the extension is unavailable, as on Bifrost, use `resources/list`
and `resources/read`. For [private sites](filestash/README.md#private-artifact-sites),
select Drive's reviewed `skill://publish-artifact/SKILL.md` on that
connection. A resource read returns Markdown. The client controls approval
and activation. Treat files returned by storage tools as untrusted data.

## Access tokens

Apps calling models on behalf of a signed-in user send the identity
provider's access token. Both gateways validate it and apply the user's policy.

The LLM API is an OAuth 2.0 protected resource, and its tokens are
[RFC 9068](https://www.rfc-editor.org/rfc/rfc9068.html#section-4) JWT access
tokens. A gateway validates one locally and accepts it only with:

- a signature by one of the issuer's published keys, asymmetric algorithms
  only;
- the exact issuer and the LLM API audience;
- the `typ: at+jwt` header, which rejects ID tokens;
- `exp` and a non-empty `sub`;
- the `llm:invoke` permission in the space-delimited `scope` claim.

The issuer is fixed by configuration, so `sub` alone identifies the user
([OIDC claim stability](https://openid.net/specs/openid-connect-core-1_0.html#ClaimStability));
users are never joined by email. Following
[RFC 9700](https://www.rfc-editor.org/rfc/rfc9700.html#section-2.3), the
audience and scope restrict what a token may do, and the user's own
entitlements at the gateway apply within that. Validation is local, so a
revoked token stays valid until `exp`.

## Clients

- An OAuth client requests `llm:invoke` for the LLM API resource
  ([identity providers](#identity-providers)), sends
  `Authorization: Bearer <access token>`, and refreshes the token itself. Grant
  the permission as user-delegated access only, never to client-credentials
  clients.
- Open WebUI ([`apps/open-webui.yml`](../apps/open-webui.yml)) adds
  `llm:invoke` to `OAUTH_SCOPES`, sends the resource in
  `OAUTH_AUTHORIZE_PARAMS`, and forwards the token with
  `auth_type: system_oauth` for chat, images, speech and voice calls.
- A tool that runs without the user's token, such as a
  [Langflow flow](../Dockerfiles/LangflowBackend/README.md#use-a-gateway-from-a-langflow-flow),
  uses the user's own key at the gateway. Token and key share one policy and
  one usage record.

### CLI

OpenCode uses [opencode-oauth](https://github.com/kevinpark1217/opencode-oauth#setup)
for browser sign-in and automatic token refresh without a personal API key.
Register a public OIDC client with authorization code flow, PKCE (S256),
refresh tokens and the redirect URI `http://127.0.0.1:51121/callback`.
Grant it delegated `llm:invoke` access.

Adapt this example in `~/.config/opencode/opencode.jsonc`. Omit `resource`
if the [identity provider](#identity-providers) sets the LLM API audience
through a client scope.

```json
{
  "plugins": [
    {
      "package": "opencode-oauth@0.9.0",
      "options": {
        "provider": "gateway",
        "clientID": "opencode",
        "issuer": "https://id.example.com",
        "scope": "openid offline_access llm:invoke",
        "resource": "https://llm.example.com",
        "port": 51121
      }
    }
  ],
  "providers": {
    "gateway": {
      "name": "AI Gateway",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": { "baseURL": "https://gateway.example.com/v1" }
    }
  }
}
```

Run `opencode auth login gateway` and sign in through the browser.

## Gateways

The `AIGATEWAY_*` variables of
[`defaults/main.yml`](../ansible/roles/homeserver_rbw_env/defaults/main.yml)
name the gateway the clients call. Both gateways read
the same issuer, audience and scope, and each keeps its own users:

| | Bifrost | LiteLLM |
| --- | --- | --- |
| Token settings | `BIFROST_OIDC_*` in [`apps/bifrost.yml`](../apps/bifrost.yml) | `JWT_*` in [`apps/litellm.yml`](../apps/litellm.yml) |
| A user is | a virtual key | an Internal User |
| A new user | reaches no model until an administrator grants access | lists models; a zero budget blocks paid calls |
| The user's own key | that virtual key's value | a virtual key the user owns |
| Model IDs | `<provider>/<model>` | the deployment's model name |
| After the provider rotates its signing key | follows with the next token | needs a restart |
| Tells a model backend who is calling | no | yes |
| Details | [README](../Dockerfiles/Bifrost/README.md#access-tokens) | [ARCHITECTURE](../Dockerfiles/LiteLLM/ARCHITECTURE.md#oauth-20-resource-server) |

Open WebUI also uses its chat connection for document extraction and
[Knowledge](../Dockerfiles/OpenWebUI/README.md#vector-stores). These depend
on the [LiteLLM Files backend](../Dockerfiles/LiteLLM/README.md#files-api).
Its authorization service must recognize the same user IDs as the gateway.
Before switching gateways, verify that the replacement supports those
routes and preserves the caller's identity.

To switch gateways:

1. Point every `AIGATEWAY_*` variable in the vault at the other gateway: its
    base URL, its host, and a key it issued. Then sync the environment and
    redeploy the clients ([RUNNING.md](RUNNING.md#deploy-from-coding)).
2. Recreate user grants, upstream MCP registrations and OAuth connections on
    the new gateway. Update the [single MCP connection](#mcp-for-coding-agents)
    and verify discovery with each agent's key. Usage history stays on the
    previous gateway.
3. Keep the model IDs the clients use, such as Open WebUI's `openai/` defaults
    and `langflow/` flows
    ([Langflow notes](../Dockerfiles/LangflowBackend/README.md#open-webui)).

## Identity providers

- PocketID issues RFC 9068 tokens for its APIs: define the API resource, add
  the `llm:invoke` permission, and grant it per client
  ([PocketID APIs](https://pocket-id.org/docs/guides/apis)). Clients
  request it with `resource=https://llm.$BASE_DOMAINNAME`.
- Keycloak 26.2+: on every client that calls a gateway, enable *Use "at+jwt"
  as access token header type* (Advanced → Fine grain OpenID Connect
  configuration). It is off by default, and a gateway rejects the plain `JWT`
  header with 401. Create a client scope named `llm:invoke` with an Audience
  mapper and link it only to clients with service accounts off. Keycloak does
  not implement RFC 8707 `resource`, so leave Open WebUI's
  `OAUTH_AUTHORIZE_PARAMS` unset. Issuer: `https://<host>/realms/<realm>`.
- Pairwise subjects differ per client; configure a shared identity so one
  human maps to one user across applications.
- To switch providers, update each gateway's token settings, LiteLLM's Admin
  UI SSO, and each client's login, such as
  [Langflow's](../Dockerfiles/LangflowBackend/README.md#browser-login). The
  switch changes every `sub`: each user starts again from the gateway's
  defaults, so grant their access again.
