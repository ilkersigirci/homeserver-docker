# Open WebUI

The image builds the UI from the source release matching the pinned official
Open WebUI slim runtime. Its patches let an
Open WebUI that signs users in with OIDC send each user's own OAuth token where
upstream allows only a shared key, let a Pipe describe the models it lists, let
a connection leave out models or send them to the Responses API by pattern,
set image connections from the environment, let chat documents and images go
through an OpenAI-compatible Files API, and carry a deployment's name where
upstream hardcodes Open WebUI's.

## Image contents

Each patch's header records the upstream gap, any upstream reports, what the
patch changes, and its removal check.

- [`pipes-user-context.patch`](patches/pipes-user-context.patch): a manifold
  Pipe's `pipes()` receives the user's OAuth token when it declares
  `__oauth_token__`, as `pipe()` does, so a Pipe can list each user's models
  with that user's credential.
- [`pipes-model-info.patch`](patches/pipes-model-info.patch): each `pipes()`
  entry may carry an `info` dict, which becomes the listed model's info, as a
  stored model record would provide it: description, capabilities, default
  tools, Filters, and Chat Variables form. A stored record still replaces it.
  Upstream declined this ([open-webui#23047](https://github.com/open-webui/open-webui/issues/23047)).
- [`openai-exclude-model-ids.patch`](patches/openai-exclude-model-ids.patch):
  an OpenAI connection's `exclude_model_ids` in `OPENAI_API_CONFIGS` holds a
  list of glob patterns, such as `["acme/*"]`, matched against the provider's
  model IDs. Each time Open WebUI lists models, the matching ones are left out
  of that connection, so a deployment can hide a model family, such as the
  models a Pipe already serves, while new provider models still appear,
  without stored model records or a `model_ids` allowlist. Any other value
  hides no model. Upstream tracks pattern support in the Model IDs filter as
  an open idea ([open-webui#23711](https://github.com/open-webui/open-webui/discussions/23711)).
- [`openai-responses-model-ids.patch`](patches/openai-responses-model-ids.patch):
  an OpenAI connection's `responses_model_ids` in `OPENAI_API_CONFIGS` holds a
  list of glob patterns, such as `["langflow/*"]`, matched like
  `exclude_model_ids`; a workspace model matches by its base model. Matching
  models use the Responses API, as `"api_type": "responses"` does for a whole
  connection, and the connection's other models keep its API type. Any other
  value matches no model. A gateway's Responses-only models, such as Langflow
  flows, then get Responses end to end next to Chat
  Completions models, such as vLLM ones, without a second connection whose
  `model_ids` allowlist every new model would have to join. Upstream closed a
  per-model API type request as not planned
  ([open-webui#22905](https://github.com/open-webui/open-webui/issues/22905));
  once that filter accepts patterns (open-webui#23711), such a second
  connection replaces this patch.
- [`speech-system-oauth.patch`](patches/speech-system-oauth.patch):
  speech-to-text, text-to-speech (the `openai` and `openai-realtime` engines),
  and realtime voice calls authenticate like the OpenAI connection with the
  same base URL. When that connection's `auth_type` is `system_oauth`, they
  send the user's OAuth token instead of their configured key; otherwise they
  keep the key. Only the auth type is shared; the connection's custom headers
  still apply to chat only.
- [`image-connections-env.patch`](patches/image-connections-env.patch):
  `IMAGE_CONNECTIONS` holds a JSON array of the image connections that image
  generation and editing run on, in the shape the Admin Settings **Images &
  Videos** page saves through `POST /api/v1/images/config/update`. Unless
  persistent config already stores image connections, startup loads it in
  place of the legacy single-engine image settings, which it then ignores, so
  a connection can use any upstream auth type, such as `system_oauth`, and
  keep a stable `id` for its `{id}:{model}` model references. An invalid
  value, such as bad JSON, an invalid connection, or a repeated `id`, stops
  startup rather than falling back to the legacy defaults, which send
  `OPENAI_API_KEY`. A connection without `access_grants` is admin-only, as
  upstream treats it.
- [`openai-files-api.patch`](patches/openai-files-api.patch): chat documents
  and images use an OpenAI-compatible Files API, such as one behind LiteLLM's
  `files_settings`. Models that read files by ID receive both by ID, and
  files-api can extract the text of the document types it parses; see
  [Files API](#files-api).
  Upstream closed both native file input PRs unmerged
  ([open-webui#27627](https://github.com/open-webui/open-webui/pull/27627),
  [open-webui#27998](https://github.com/open-webui/open-webui/pull/27998)).
- [`workspace.patch`](workspace.patch) and [`vector-stores.patch`](patches/vector-stores.patch)
  connect [Knowledge](#vector-stores) and the chat pickers to the same gateway.
  Remove these patches and the corresponding files in `src/` when upstream
  supports per-user OAuth management, attachment and retrieval against the
  OpenAI Vector Stores API.
- [`webui-name-suffix-env.patch`](patches/webui-name-suffix-env.patch):
  `ENABLE_WEBUI_NAME_SUFFIX=false` keeps `WEBUI_NAME` without upstream's
  " (Open WebUI)" suffix; see [Branding](#branding).
- [`mfa-issuer-webui-name.patch`](patches/mfa-issuer-webui-name.patch):
  authenticator apps list a user's two-factor account under `WEBUI_NAME`
  instead of "Open WebUI".

A user without an OAuth session gets no token, never a fallback to a shared
key. [`tests/`](tests/) checks every patch against the patched modules on
every build.

The connection dialog in Admin Settings does not show `exclude_model_ids` or
`responses_model_ids`, and saving that connection there drops both. With
`ENABLE_PERSISTENT_CONFIG: false`, as in
[`apps/open-webui.yml`](../../apps/open-webui.yml), the next restart restores
them from `OPENAI_API_CONFIGS`, and the image connections from
`IMAGE_CONNECTIONS`, so change those connections there.

## Files API

| Variable | Meaning |
| --- | --- |
| `OPENAI_FILES_API_BASE_URL` | Files API base URL, including `/v1`; both features need it. |
| `OPENAI_FILES_API_KEY` | Key used unless the OpenAI connection with the same base URL uses `system_oauth`. |
| `OPENAI_FILES_API_PARAMS` | JSON object of string query parameters for every Files API request, such as `{"provider":"litellm_proxy"}` to select LiteLLM's `files_settings` entry. |
| `OPENAI_FILES_API_MODELS_REGEX_PATTERN` | Model IDs that receive `OPENAI_FILES_API_FILE_EXTENSIONS` documents and stored images by file ID, such as `^langflow/`; they must read Responses parts. A workspace model matches by its base model. Empty, invalid, or set without a base URL sends none; the last two log an error at startup. |
| `OPENAI_FILES_API_TIMEOUT` | Seconds each Files API request may take, and the longest wait for a document's text extraction; default `300`. |
| `OPENAI_FILES_API_FILE_EXTENSIONS` | Comma-separated extensions of the document types files-api extracts: the `openai_files` engine extracts them there, and matching models receive them by file ID. Other files keep Open WebUI's handling, as upstream's `MINERU_FILE_EXTENSIONS` does for its `mineru` engine; default `pdf,docx,doc,pptx,ppt,xlsx,xls`. Extend it as files-api extracts more types. |
| `CONTENT_EXTRACTION_ENGINE` | `openai_files` extracts those uploads' text through the Files API; without a base URL, their processing fails. |

### Sending files by ID

Open WebUI uploads a file the first time it needs one, with
`purpose=user_data`, and keeps the returned ID in the file's metadata. In a
saved chat, each user message sent to a matching model carries its listed
documents as standard Chat `file` parts with that ID. Each raster image Open
WebUI stores and the message shows becomes, in place of its `image_url` part,
an `input_image` part with that ID and the image's `detail`, so the model
reads the image from the Files API instead of a data URL that every later
turn would send again. A model that uses the Responses API, through
`"api_type": "responses"` or `responses_model_ids`, receives the documents as
`input_file`, as a Langflow flow does, and the images unchanged; LiteLLM
converts Chat `file` parts the same way for a deployment with
`model_info.mode: responses`. Chat Completions has no image part with a file
ID, so a matching model must read Responses parts, as such a connection or a
Pipe that calls the Responses API does. Open WebUI's retrieval, file tools,
and attached files context leave the files sent by ID out.

Open WebUI handles the rest as usual: audio and video; images it does not
store, such as data URLs, and SVG images; other files, whose text it extracts
itself, since the Files API could not; files the user cannot read; files whose
upload fails, which it logs; and documents in temporary chats, whose messages
carry no files. A file has one ID, uploaded with the credential of the user
Open WebUI first needs it for, to extract its text or to send it, and Open
WebUI sends that ID for every user who can read the file. Under
[Files API ownership](../LiteLLM/ARCHITECTURE.md#files-api-ownership), with a
`system_oauth` connection the first user owns that upload. A backend
that calls LiteLLM with `on_behalf_of` gets the current user's file access.
Sharing a chat grants no file access by itself, so retrieving a file may
return 404. Open WebUI reuses the stored ID without checking it again.

### Extracting text

With the `openai_files` engine, processing an upload with a listed extension
waits, with the OpenAI SDK's `files.wait_for_processing` checking every 2
seconds, until the Files API reports the file `processed`; an `error` status
fails the processing with its `status_details`. It then stores the markdown
files-api's parser made of it, from `GET /files/{file_id}/content?format=markdown`
(without `format` that path returns the original upload). Every files-api parser
writes one markdown document, whatever the file type; a response that is not
`text/markdown`, such as a proxy's sign-in page, fails the processing. A failure
shows the error and keeps the file attached, so models that read files by ID
still receive it.

Other uploads, and documents Open WebUI downloads from the web, such as PDFs in
search results, use the built-in loaders; in the slim image those read only
text, HTML, and CSV. The admin **Documents** page lists no such engine, and
saving that page writes its engine value over `CONTENT_EXTRACTION_ENGINE`; after
saving it, check that `GET /api/v1/retrieval/config` still reports
`openai_files`.

Requests go through the image's OpenAI SDK, with its retries, and
authenticate like the OpenAI connection with the same base URL, as in
`speech-system-oauth.patch`. Removing a chat attachment leaves the
original in the Files API.

## Vector Stores

Set `ENABLE_OPENAI_VECTOR_STORES=true` and configure an OpenAI connection
using `system_oauth` at `OPENAI_FILES_API_BASE_URL`. This binds operations
to the signed-in user's credential. A shared key never substitutes for it.
The service also supplies `/vector_stores/options` and the
`include_permissions` extension for the management UI.

In **Workspace → Knowledge**, personal stores default to **Private**.
System administrators and designated admin services can access them.
Managers can still read their employees’ original uploads in Files.
Set **Access** at creation or under
**Edit knowledge base** to share extracted text and search with one team
and its subteams. Choose **Private** to revoke that read-only access.
For department ownership, choose the department under **Owner** at creation.
Stores marked **Service account** have no team sharing controls.
The gateway supplies eligible Keycloak group IDs and store permissions.

Upload a document, wait for **Ready** and test retrieval. In chat, choose
**+ → Attachments → Attach Knowledge** or use the knowledge picker. Existing
local knowledge remains accessible through **Local knowledge** with its own
workspace permissions.

Removing a document or deleting a knowledge base leaves its source in
Files. If the gateway definitively rejects a new upload's attachment
with 400, 403 or 404, the UI requests deletion of that new upload only.
The workspace never automatically retries a POST. On a timeout or
server error, refresh the store before trying again. The attachment may
already have succeeded, so the upload stays in Files. A file-specific
rejection lets the other selected uploads proceed. An uncertain result
stops the selection and reports which upload to check.

The picker carries IDs. For an ordinary model, the server searches the
selected stores for the current turn and uses Open WebUI's source display.
Search uses the first 8,192 characters of the question. If a store is
unavailable the other results remain usable. Both the UI and the model
receive a warning about the incomplete search.
A Pipe advertising `info.meta.capabilities.vector_store_search` receives
`vector_store_ids` in its metadata and performs retrieval itself. Limit the
selection to eight stores. Revocation affects future retrieval. Chat history
can still contain earlier answers and excerpts.

## Branding

The Open WebUI License lets a deployment change Open WebUI's branding only
with 50 or fewer end users in any rolling 30 days, written permission, or an
enterprise license. An enterprise license (`LICENSE_KEY`, or its offline
`l.data` file) sets the name and logos itself. Otherwise, set `WEBUI_NAME`
with `ENABLE_WEBUI_NAME_SUFFIX=false`, and mount the deployment's logos
read-only over upstream's files in `/app/build/static/`:

- One PNG logo at `favicon.png`, `favicon-96x96.png`, `favicon.ico`,
  `apple-touch-icon.png`, `logo.png` (the installed app's icon), `splash.png`
  and `splash-dark.png` (the loading screen, where a wordmark also fits), and
  at `/app/build/favicon.png`, the default model image. Browsers decode a PNG
  served as `favicon.ico`.
- An SVG at `favicon.svg`, which browsers prefer for the tab icon. A PNG
  under that name fails to decode, so wrap a PNG-only logo in an SVG:

  ```sh
  printf '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><image href="data:image/png;base64,%s" width="100" height="100"/></svg>' "$(base64 -w0 logo.png)" > favicon.svg
  ```

Open WebUI copies `/app/build/static` into its writable static directory at
every start, so changed logos take effect at the next restart, with no code
or image change. Compose bind mounts and Kubernetes ConfigMap keys mounted
with `subPath` work the same way. Logos belong to each deployment's
configuration, never to this image. The first-run page, which only the first
admin sees before any account exists, keeps upstream's text.

## Customizing

Use the first of these that covers a change; each later one costs more at
every upgrade:

1. Environment variables. `ENABLE_PERSISTENT_CONFIG: false` keeps the
    Compose file the source of truth.
2. Mounted static files, as in [Branding](#branding). Every page loads
    `/static/custom.css` and `/static/loader.js`, so mounted copies restyle
    the UI or hide its elements without a frontend build.
3. Functions (Filters, Pipes, Actions) and Tools, upstream's plugin API.
4. LiteLLM guardrails, for rules every client must follow, such as content
    filters.
5. A patch here: one upstream gap per patch, opt-in when the behavior is
    deployment-specific, with a test and a removal check.

Patching the frontend would mean rebuilding it in this image and rebasing the
Svelte changes at every release.

## Closed networks

Upstream settings cover an isolated deployment:

- Internal CA: point `SSL_CERT_FILE` and `REQUESTS_CA_BUNDLE` at a mounted
  PEM bundle that includes it. Outgoing requests, OAuth sign-in, and
  embedding requests then trust it. The bundle replaces the default trust
  store, so include any public CAs still needed.
- `OFFLINE_MODE=true` stops model downloads, update checks, plugin package
  installs, and catalog lookups.
- `ENABLE_PROFILE_IMAGE_URL_FORWARDING=false` stops redirects to external
  profile images, such as Gravatar's.
- `TITLE_GENERATION_PROMPT_TEMPLATE` and `QUERY_GENERATION_PROMPT_TEMPLATE`
  replace the default task prompts, for example to keep titles and search
  queries in the chat's language.
- `RETRIEVAL_SYSTEM_CONTEXT=true` puts the text of attached files in the
  system message, which LiteLLM guardrails skip with
  `skip_system_message_in_guardrail`.

## Updating

`IMAGE_VERSION` selects the official tag and the published tag. Match
`SOURCE_VERSION` to the tag without `-slim` and update the checksum of the
GitHub source tarball. The workspace build uses the release's Pyodide assets.
Test sign-in, the workspace and the chat picker after rebasing. Open a
delete confirmation and follow an in-app link to a different store.
Check that the dialog closes without a request to delete either store.

The build applies every patch under `patches/` with zero fuzz and runs
`tests/`, so an upstream change near a patch stops the build for review.

At each Open WebUI upgrade, check each patch's removal condition first. Rebase
a patch that no longer applies by editing the upstream files from the new image
and regenerating the diff. Remove a patch, its test, and its entry above once
an official release provides the behavior.
