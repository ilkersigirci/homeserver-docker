# Open WebUI

The [frontend](frontend/) builds from the source release matching the pinned
official slim runtime. The [backend](backend/) serves the resulting UI.
Both ship in one image. See the [contributor guide](AGENTS.md) to work on
either side independently.

## Image contents

Check the patch headers for upstream reports and removal criteria.

- [`pipes-user-context.patch`](backend/patches/pipes-user-context.patch): a manifold
  Pipe's `pipes()` receives the user's OAuth token when it declares
  `__oauth_token__`, as `pipe()` does, so a Pipe can list each user's models
  with that user's credential.
- [`pipes-model-info.patch`](backend/patches/pipes-model-info.patch): each `pipes()`
  entry may carry an `info` dict, which becomes the listed model's info, as a
  stored model record would provide it: description, capabilities, default
  tools, Filters, and Chat Variables form. A stored record still replaces it.
  Upstream declined this ([open-webui#23047](https://github.com/open-webui/open-webui/issues/23047)).
- [`openai-model-ids.patch`](backend/patches/openai-model-ids.patch) uses
  provider ID glob patterns to hide models a Pipe already serves and select
  Responses for flows on the same connection as Chat Completions models.
  Both patterns apply to the provider's ID before prefixing. Workspace
  models use the base model's ID.
- [`speech-system-oauth.patch`](backend/patches/speech-system-oauth.patch):
  speech-to-text, text-to-speech (the `openai` and `openai-realtime` engines),
  and realtime voice calls authenticate like the OpenAI connection with the
  same base URL. When that connection's `auth_type` is `system_oauth`, they
  send the user's OAuth token instead of their configured key; otherwise they
  keep the key. Only the auth type is shared; the connection's custom headers
  still apply to chat only.
- [`image-connections-env.patch`](backend/patches/image-connections-env.patch):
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
- [`openai-files-api.patch`](backend/patches/openai-files-api.patch): chat documents
  and images use an OpenAI-compatible Files API, such as one behind LiteLLM's
  `files_settings`. Models that read files by ID receive both by ID, and
  files-api can extract the text of the document types it parses; see
  [Files API](#files-api).
  Upstream closed both native file input PRs unmerged
  ([open-webui#27627](https://github.com/open-webui/open-webui/pull/27627),
  [open-webui#27998](https://github.com/open-webui/open-webui/pull/27998)).
- [`s3-atomic-download.patch`](backend/patches/s3-atomic-download.patch)
  replaces the local copy only after an S3 download completes. A concurrent
  preview or upload to the Files API can finish reading the previous copy.
- [`vector-storage-disabled.patch`](backend/patches/vector-storage-disabled.patch)
  lets Slim run with plain PostgreSQL when the gateway owns all knowledge.
  The upstream embedding bypass still opens a vector client during file cleanup.
- [`workspace.patch`](frontend/patches/workspace.patch) and
  [`vector-stores.patch`](backend/patches/vector-stores.patch)
  connect [Knowledge](#vector-stores) and the chat pickers to the same gateway.
  Both Files and Vector Stores use [the same client](backend/src/open_webui/utils/openai_files.py).
  Keep it while either feature needs it. Remove the Vector Stores patches
  when upstream supports per-user OAuth management, attachment and retrieval
  against the OpenAI Vector Stores API, including original downloads.
- [`file-preview.patch`](frontend/patches/file-preview.patch) connects the native
  viewer to original files, indexed text and Office previews. Uploaded HTML
  stays isolated from the WebUI origin.
- [`pdf-lazy-pages.patch`](frontend/patches/pdf-lazy-pages.patch) keeps
  PDF.js from reading every page header when it opens a scan with a flat
  page list. Some scanners put a large image between consecutive headers.
- [`offline-site-icons.patch`](frontend/patches/offline-site-icons.patch) uses
  [the local `/favicon.png`](#branding) for web search results and citations
  when `OFFLINE_MODE=true` or the viewer is signed out.
- [`webui-name-suffix-env.patch`](backend/patches/webui-name-suffix-env.patch):
  `ENABLE_WEBUI_NAME_SUFFIX=false` keeps `WEBUI_NAME` without upstream's
  " (Open WebUI)" suffix; see [Branding](#branding).
- [`mfa-issuer-webui-name.patch`](backend/patches/mfa-issuer-webui-name.patch):
  authenticator apps list a user's two-factor account under `WEBUI_NAME`
  instead of "Open WebUI".

A user without an OAuth session gets no token, never a fallback to a shared
key.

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

For image previews, add `blob:` to `img-src` in the deployment's enforced
page policy. Both local and shared knowledge viewers use blob URLs on the
page itself, outside `IFRAME_CSP`. Markdown images can load from any host
allowed by `img-src`.

In **Workspace → Knowledge**, personal stores default to **Private**.
System administrators and designated admin services can access them.
Managers can still read their employees’ original uploads in Files.
Set **Access** at creation or under
**Edit knowledge base** to share originals, indexed text and search with
one team and its subteams. Choose **Private** to revoke that read-only access.
For department ownership, choose the department under **Owner** at creation.
Stores marked **Service account** have no team sharing controls.
Files determines eligible groups and permissions. The gateway supplies their
synced team paths for display. An unnamed team cannot be selected, but the
owner can still revoke a share while the directory is unavailable.

The viewer needs the store content extension `?format=original` because
the index can contain parser output instead of the uploaded text. If the
original is unavailable (404) or the service returns an indexed page in
its place, **Indexed text** still offers a text download when available.
PDF previews, media playback and original downloads use the browser
session directly. Keep byte ranges enabled through the gateway. Text and
HTML previews stop if a proxy ignores the range. PDF.js uses ranges to
load the first page separately. The PDF layout and resources shared by
multiple pages determine how much data the viewer needs.
Self-contained HTML opens as a static page. Choose **Enable interactivity**
for a document you trust, or **File actions → View source** to inspect it.
Switching documents resets this choice. If the button is missing, check
the iframe script preference. The server’s preview policy still applies.
Keep scripts and styles inline. Incomplete HTML previews stay in text view.

Large text previews show a labeled excerpt. Large CSV and TSV previews
use plain text because the table renders every cell. Download the original
for the complete file. Word documents and presentations open in the same
viewer as PDFs. Files reuses the PDF that MinerU saves during extraction.
If no PDF is available, Files requests one on demand. Workbooks show a
sample of the first sheet after indexing.
Choose **Show print layout** to see the printable pages. If conversion
fails, **Retry** requests a new preview. The original download and
**Indexed text** stay available separately. Use **File actions →
Download indexed text** for the complete extraction without loading it into
the editor.

Upload files or a directory, or drop them on the file list, wait for
indexing to finish and test retrieval. The Vector Stores API has no
directories, so a file from a directory keeps its path as its name and the
list shows the directory beside it. As in upstream's directory upload, a
path from a directory is left out if one of its segments begins with a dot.
A name the store already lists is skipped, so choosing the same selection
again sends only the others. To replace a file, remove it first. Two people
uploading the same files at once can still add a name twice.
**Upload → Add from Files** lists your own chat and knowledge uploads, even
for administrators. Anyone with read access to the destination can download
the originals. A delayed job retries automatically. For failed jobs, use
**Retry** or **Retry eligible files** to reuse the stored bytes. Both
require permission to change and publish the source as well as write to the store.

New knowledge uploads stream through WebUI and the gateway. Preserve
the multipart boundary and Content-Length through ingress. Files API
checks the file size after reading the form. The browser also checks
the configured limit before sending a file. Native chat uploads still
need local temporary space.

In chat, choose **+ → Attachments → Attach Knowledge** or use the knowledge
picker. Select an attached knowledge base to open it beside the chat.
Reopen the picker to refresh the list. With local vectors enabled, **Local
knowledge** opens the native catalog with its own workspace permissions.

Use `VECTOR_DB=disabled` only on deployments without a local index. Enable
the document and web search embedding bypasses and turn off native memory.
Local indexing, knowledge edits and semantic memory require a vector backend.
The switch leaves any existing data in place. Back up and check for local
collections before changing database images.

Files uploaded directly to Knowledge are deleted after their last knowledge
base releases them, including when another editor removes them or the
knowledge base expires. To move a file, add it to the destination before
removing it from the source. **Add from Files** preserves the original
retention policy. Chat uploads and older files without this policy stay
in Files.

If the gateway definitively rejects a new upload's attachment
with 400, 403 or 404, the UI asks Files to delete the new upload only
if it is still unattached.
The workspace never automatically retries a POST. On a timeout or
server error the attachment may already have succeeded, so the upload
stays in Files. A file-specific rejection lets the other selected uploads
proceed. Any other failure stops new uploads and reports the failed files
and how many were not sent.

Each percentage measures the upload to Open WebUI. **Storing…** means all
bytes have left the browser. Cancel removes a waiting file immediately and
interrupts a transfer only if the next progress report shows bytes still
to send. **Cancel all** includes files hidden by search. Reports can lag
behind the network, so check the list before retrying an interrupted file.

The picker carries IDs. For an ordinary model, the server searches the
selected stores for the current turn and uses Open WebUI's source display.
Search uses the first 8,192 characters of the question. If a store is
slow or unavailable the other results remain usable. Both the UI and the
model receive a warning about the incomplete search. In LiteLLM, open
the session on a chat request to see retrieval alongside model calls.
Standalone workspace searches have their own log entries.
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

## Closed networks

Upstream settings cover an isolated deployment:

- Internal CA: point `SSL_CERT_FILE` and `REQUESTS_CA_BUNDLE` at a mounted
  PEM bundle that includes it. For S3, also point `AWS_CA_BUNDLE` at that
  bundle. Include any public CAs still needed.
- `OFFLINE_MODE=true` stops model downloads, update checks, plugin package
  installs and catalog lookups. [The UI patch](#image-contents) also stops
  requests to Google for site icons.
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
GitHub source tarball. Test sign-in, saving a Function, the workspace and the
chat picker after rebasing. Open a delete confirmation and follow an in-app
link to a different store. Check that the dialog closes without a request to
delete either store.

Check each patch's removal condition first. Once upstream provides the
behavior, remove the patch, its tests, its entry above and any unused modules.
Check the [source paths](AGENTS.md#adding-a-feature) against the new release before
building. Docker would overwrite any upstream file at the same path.
[Rebase and test](AGENTS.md) the remaining patches.
