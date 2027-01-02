# Filestash

Follow the [custom image guide](../../Dockerfiles/Filestash/README.md)
to verify plugin downloads or update Filestash. After changing
the image, pin the published digest in the
[Filestash service](../../apps/filestash.yml).

## Configuration

The admin console shows read-only settings. Edit
[config.json](../../configs/filestash/settings/config.json) in Git and
restart Filestash after deploying it. Keep the middleware parameters as
JSON objects. The [adapter](../../Dockerfiles/Filestash/backend/src/pkg/config/config_state.go)
converts them to the strings Filestash expects.

After changing [vault fields](../../ansible/host_vars/nas.yml),
[sync the environment](../RUNNING.md#deploy-from-coding) and recreate the
service. Preserve the signing key across deployments and restores so
sessions and shared links remain valid.

## Themes

To switch themes, set the [stylesheet name](../../configs/filestash/themes/)
without its extension in [Compose](../../apps/filestash.yml) and recreate
the service. Choose Filestash for the original styles with the same sidebar,
toolbar and Move picker. The [theme plugin](../../Dockerfiles/Filestash/backend/src/plugin/plg_filemanager_theme/)
loads CSS on startup, so restart after editing a stylesheet and reload the
browser.

Use the [Drive palette](../../configs/filestash/themes/Drive.css) as the
starting point for a new theme. Keep the palette shared across the connection
chooser, file manager, dialogs and [admin console](../../Dockerfiles/Filestash/backend/src/plugin/plg_filemanager_theme/admin.css).
Keep layout rules scoped to each view and preserve the row heights used by
virtual scrolling.
Only install trusted themes because they also style admin controls.
Use `git add -f` for new stylesheets.

## Installed app

Install the app from Firefox on Android. Chromium animates every back
swipe over a dimmed copy of the previous page, and on a tablet it colours
the status bar like its own tab strip. A page can change neither.

## Starred and Recent

The [Recent widget](../../Dockerfiles/Filestash/backend/src/plugin/plg_widget_recent/)
stores both lists in Filestash's state directory so the browser and PWA
share them. Each storage connection has its own lists. OpenID accounts
are identified by issuer and subject, even when the storage credentials
are shared. Sign out and back in if an older session cannot load them.

Both lists open from the sidebar, or from the toolbar when the sidebar
is hidden. They span folders, so choose **Show in folder** to rename,
move, share or delete an item.

Shortcuts point to paths. After moving or renaming an item, select the
old shortcut in its list, choose **Remove from Starred** and star the new
path. Removing a shortcut leaves the file alone. Recent tracks viewer
opens, including previews that fail to load. It is not an audit log.

## Search

The [local search engine](../../Dockerfiles/Filestash/backend/src/plugin/plg_search_local/)
keeps a filename index for each allowed ZFS dataset on the SSD that holds
Filestash state. It assumes all local accounts have the same access to
the storage root. Shared links and narrower local roots cannot query it.
Remote backends use Filestash's stateless search. Search is unavailable
in the MCP preview to avoid walking every mounted folder.

Search covers the current folder and its descendants. Short queries match
the beginning of a name. From three characters, they also match inside a
name. Combine words with spaces, or narrow a search with `ext:pdf`,
`type:file` or `type:folder`. Opening a result can wake a disk. Searching
and paging through results use the index alone.

The [allowlist](../../configs/filestash/settings/config.json) separates
SSD datasets from HDD datasets. After a restart, Filestash scans the SSD
and serves saved HDD results immediately. A new HDD index stays pending
until the pool is active. The [activity check](../../Dockerfiles/Filestash/backend/src/plugin/plg_search_local/activity_linux.go)
reads OpenZFS statistics from memory. It uses recent disk activity as a
signal to catch up on changes and restore directory watches automatically.
A copy into a sleeping pool can take until ZFS commits the write, plus
the time to scan the dataset, to appear in search.

Once installed, watches track changes from Filestash, SMB and SFTP even
across disk sleep cycles. Lost watches are retried automatically. Periodic
scans catch changes that can bypass watches, such as a ZFS rollback. HDD
scans always wait for pool activity. If statistics are unavailable, search
keeps serving the last index. The search bar shows pending, cached or
incomplete coverage.

The activity check ignores memory cache misses when the host has a populated
secondary read cache (L2ARC) or its size is unknown. Directory access times
must stay disabled to avoid writes during scans. Mount mismatches,
directory permissions and host inotify limits can affect coverage. Keep the
index private and reserve SSD space for a write-ahead log as large as the
largest dataset index.

## Storage

The sidebar meter comes from the
[local backend](../../Dockerfiles/Filestash/backend/src/plugin/plg_backend_local/usage_linux.go).
Used space matches `df` for the datasets mounted in the local storage
mapping, so snapshots and datasets outside the mapping are left out.

The S3 connection uses the VersityGW root account. Anyone admitted to
that connection can modify files in every bucket. To restrict access,
provision a [dedicated IAM user](../versitygw/README.md#app-access-keys)
for the required buckets, map its keys in [Compose](../../apps/filestash.yml)
and recreate Filestash. Existing sessions and shares keep their original
credentials. Revoke old shares and rotate the old keys to invalidate them.

## Office documents

Office documents open in Collabora through Filestash's WOPI integration.
If the editor is unavailable, use **Download** in the file menu to open
a local copy. If a writable document opens without editing controls,
check the [WOPI patch](../../Dockerfiles/Filestash/backend/patches/wopi.patch)
against the actions returned by Collabora's discovery endpoint.

## HTML pages

A stored page may come from anywhere, so the
[preview](../../Dockerfiles/Filestash/frontend/src/pages/viewerpage/application_html.js)
shows it without running its scripts. Only run scripts in pages you
trust. The sandbox separates them from Drive and blocks ordinary network
fetches, but a page can still navigate its frame to permitted
destinations. WebRTC can send the page, its address and anything you type
to another machine.

The [Drive routers](../../apps/filestash.yml) select a
[browser policy](../../configs/traefik3/rules/chain-filestash.yml) for each
request. Fetch metadata tells Traefik whether Drive opened a frame, but
cannot distinguish the preview from another Drive page. Only the preview
should request scripts. Pasted addresses, shared links and browsers
without fetch metadata get a static page.

When Filestash adds a route that returns stored bytes, exclude it from the
UI router, include it in the raw-file router and add a case to the
[router test](../../scripts/traefik-headers-test.sh).

The ebook reader is the other place where Drive frames stored markup.
Filestash asks epub.js for chapters without scripts, but the release it
bundles ignores that and runs them as Drive, so the
[image](../../Dockerfiles/Filestash/Dockerfile) swaps in one that
sandboxes each chapter.

The [smoke test](../../Dockerfiles/Filestash/README.md) bypasses Traefik,
so it covers the preview's controls and not the sandbox.

## OpenID Connect

Register a confidential authorization code client with S256 PKCE.
Append `/api/session/auth/` to the public Filestash origin for the callback,
including the trailing slash. Restrict access at the provider. Everyone the
client admits can write to the same NAS mounts, regardless of admin group.

The [OpenID plugin](../../Dockerfiles/Filestash/backend/src/plugin/plg_authenticate_openid/)
reads claims from the signed ID token. Include any mapped attributes and
a `groups` array in that token. An exact match with the group configured
in [Compose](../../apps/filestash.yml) opens a Filestash admin session.
In SSO-only mode, use **Admin console** beside Refresh to open it, then
the back arrow to return to files. Shared links omit this shortcut.
Both sessions use the [Filestash cookie timeout](../../configs/filestash/settings/config.json)
in minutes. Sign out and back in to pick up membership changes or a new
timeout.

The home page and admin sign-in both use the local connection. Map it
and every other connection at `/login` to OpenID so the chooser has no
password forms. SSH keys and share passwords still grant access to the
gateway and individual links respectively.

Use the storage button beside Refresh to switch connections. Tabs in the
same browser profile share the session. Finish edits and transfers before
switching. Other file lists return to the new storage root. Reopen any
documents left in other tabs before editing them.

Sign in again after enabling SSO-only mode. Signing out clears browser
cookies. The provider session stays active.

Use Traefik for HTTP access logs. Filestash's own request log includes
callback query strings. Authentication events still appear in container
logs. Casting is disabled because it exposes the storage token to scripts.

When switching providers, update the HTTPS discovery URL in Compose
and the client credentials in the vault.
Apply the changes and test in a private window.
Restart Filestash if the provider changes its advertised endpoints.
Signing key rotation is automatic.

## Google Drive

Use a dedicated Google OAuth client with the Drive API enabled. Grant
[offline access](https://developers.google.com/identity/protocols/oauth2/web-server#offline)
with your own client and store the credentials in the
[NAS vault fields](../../ansible/host_vars/nas.yml). Reauthorize with
the same client if Google revokes the refresh token.

Choose Google Drive at `/login` and sign in through Pocket ID. The
[storage mapping](../../configs/filestash/settings/config.json) uses the
same verified membership as the admin console. All admins use one Google
account with read and write access. Removing membership blocks new logins.
Existing sessions and shared links can outlive that change.
Revoke the Google grant and replace the refresh token to cut off access.

The [configured owner](../../apps/filestash.yml) opens Docs, Sheets,
Slides and Drawings in Google Workspace. Keep that username in sync
with Pocket ID and sign into the Drive account in the same browser.
Google still checks its own permissions. Other admins open a read-only
preview. The owner can choose **Preview in Filestash** for the same view.
Office files open in Collabora.

Previews and downloads use [Google's PDF export](https://developers.google.com/workspace/drive/api/reference/rest/v3/files/export)
and inherit its size limit. Editing a converted Office copy could replace
the entire original, so Filestash never writes exports back. The PDF
extension in a preview path and the tags on duplicate names exist only
in Filestash. Reopen items from the folder if an old link opens as text
or reports an ambiguous name.
Renaming, moving or trashing a preview affects the original. Restore
deleted items in [Google Drive Trash](https://developers.google.com/workspace/drive/api/guides/delete).
If Google refuses to trash an item, Filestash leaves it in place.
Use Google Drive to rename items hidden because their names contain
a slash or are exactly `.` or `..`.

## MCP

To register Drive in Bifrost, choose **MCP Servers → MCP Catalog → Add MCP Server**.
Use **HTTP (Streamable)** with the [MCP endpoint](../../Dockerfiles/Filestash/backend/patches/mcp.patch)
on the Drive origin and **OAuth 2.0**. Leave **Maintain Persistent Connection**
off. If discovery blocks the private address, allow the exact Drive hostname
under **MCP Servers → MCP Settings**. Keep the registration tab open until
the catalog lists the server. The OAuth callback confirms consent. The
original tab must still complete registration. If consent succeeds but the
entry is missing, return to that tab before retrying.

Only a Pocket ID admin can authorize the [virtual filesystem](https://www.filestash.app/docs/guide/virtual-filesystem.html).
Preview the folders by choosing MCP at sign-in. OAuth replaces the active
Drive session in the same browser. Check the callback host and permissions
before approving. Each transport needs its own grant. Choose **Allow read
and write** to publish or edit files. The read-only choice omits the
publishing skill and write tools. Legacy SSE stays read-only.
Reconnect after changing transports or enabling SSO-only mode.
If Drive restarts during consent, start the flow again.

To revoke all write grants, advance the write version in
[Compose](../../apps/filestash.yml) and recreate Filestash.
Never reuse an earlier version. This preserves browser sessions and shares.

An [MCP credential](../../Dockerfiles/Filestash/backend/src/plugin/plg_handler_mcp/authorization.go)
keeps the approved mount list until the original Drive session expires,
even after browser sign-out. Reauthorize in Bifrost at expiry or after
changing the [mounts](../../configs/filestash/settings/config.json).
For a Google Drive folder, add a separate VFS mount with its own virtual
name and an absolute folder path ending in a slash. Use the Google Drive
mapping's refresh-token template and keep the role check on the connection.
New mounts default to read-only. Only mount folders whose entire contents
may be sent to a model.

## Transfers

Open **Admin console → Transfers** to monitor or cancel active web,
shared link and SFTP gateway transfers. The
[plugin](../../Dockerfiles/Filestash/backend/src/plugin/plg_middleware_transfer/)
counts bytes at the server. Buffered data can still reach the client
after cancellation. Local overwrites need space for both versions until
the upload finishes. Other backends may leave partial files.

After an unclean shutdown, stop Filestash before inspecting leftover
[staged uploads](../../Dockerfiles/Filestash/backend/src/plugin/plg_backend_local/save_linux.go).
Remove only confirmed abandoned `.filestash-*.part` files from affected
folders. Search skips these files.

## Shared links

Open **Admin console → Shares** to review links across storage connections.
The [local plugin](../../Dockerfiles/Filestash/backend/src/plugin/plg_application_shares/)
uses Filestash's share store. Revoking a link leaves its files intact.
To change access or expiry, use **Share** on the original file or folder.

The [NAS service](../../apps/filestash.yml) marks the gallery reader as
managed to prevent accidental revocation in the admin console. Verify
its replacement before revoking the old link in the file manager.

## SFTP gateway

Web and SFTP sessions share the local storage mapping. Keep its directory
absolute and preserve its password template. The local backend otherwise
repeats the admin password check on every file operation.
Sign in again after changing the mapping to refresh existing web sessions.

Before first start, create the service's SFTP bind directory with mode
`0700` owned by the service user. In it, run
`ssh-keygen -t ed25519 -N '' -f ssh_host_ed25519_key` once and create
`authorized_keys` with one approved public key per line. Protect both
the private key and the allowlist with mode `0600`. Back up the host key
so the server identity survives a restore.

Connect over the LAN or Tailscale using the configured user and published port.
Verify the fingerprint with `ssh-keygen -lf ssh_host_ed25519_key.pub`
on the NAS before accepting the host key.

Each listed key grants write access independently of OIDC group membership.
The [key plugin](../../Dockerfiles/Filestash/backend/src/plugin/plg_sftp_keys/)
reads the allowlist at login and ignores entries with OpenSSH options.
For immediate revocation, remove the key and restart Filestash to close
existing sessions.

## Activity and slow operations

The [Filestash dashboard](../../configs/grafana-lgtm/grafana/provisioning/dashboards/OTEL/Filestash.json)
counts operations recorded by the
[tracing plugin](../../Dockerfiles/Filestash/backend/src/plugin/plg_tracer_opentelemetry/).
Expand **Inspect traces** to filter the displayed rows by account or source.
Web includes shared reads, which remain anonymous. SFTP identifies the
SSH account shared by the allowed keys. MCP identifies the account that
granted access to the client.

If a web or MCP account is blank, check that the provider includes
`preferred_username` in the signed ID token. Sign in again and reauthorize
existing MCP clients. Tempo readers can see this name. If the Drive
owner changes usernames, update the [Google Drive](#google-drive)
setting before reassigning the old name.

To investigate SFTP, open a gateway trace and inspect its nested file
requests. A failed stat check can precede a successful upload.

If HTTP traffic appears but file operations are missing, list a folder
in Drive and check Tempo before troubleshooting
[metric generation](../../configs/grafana-lgtm/tempo/default.yaml).
Tracing is best effort. The plugin drops spans if its queue fills so a
[collector outage](../OBSERVABILITY.md#topology) cannot stall transfers.

## Private artifact sites

The [NAS router](../../apps/filestash.yml) serves static reports on a
separate origin. Anyone on the allowed networks can read every file in
the site folder. Keep source trees, secrets and private exports outside it.
The sandbox allows interactive scripts with bundled assets and embedded data.

The [publishing skill](../AI_GATEWAY.md#tool-and-skill-discovery) needs a
Drive write grant. The gallery lists the same folder on demand through a
single read-only link.

Recover the share database and signing key together. If the link is lost
or the local backend password changes, create a non-expiring, read-only
folder link for the sites directory in the [Drive mapping](../../configs/filestash/settings/config.json).
Save its ID in the [mapped vault item](../../ansible/host_vars/nas.yml)
and recreate Filestash.

To refresh the map after changing the fleet,
run the [map builder](../../scripts/filestash/homelab.py) with a new output
directory and publish that directory over the existing homelab artifact.
The map reflects Compose includes, even if an app's profile is inactive.

## Recovery

If the identity provider is unavailable, admin password login requires
disabling SSO-only mode in
[Compose](../../apps/filestash.yml), supplying a bcrypt hash through
`ADMIN_PASSWORD` and recreating Filestash. Re-enable SSO-only mode and
remove the temporary credential after recovery.

Restore the tracked settings, vault fields and custom image together.
The stock binary lacks the OpenID plugin and expects a different format
for the middleware settings. If only the file manager extensions break
after an upgrade, disable them with the
[build argument](../../Dockerfiles/Filestash/Dockerfile) and rebuild.

Move uses the active storage backend. Local moves require both paths to
be on the same filesystem. When a batch stops, check the destination
before retrying. Object storage may have copied only part of a folder.
