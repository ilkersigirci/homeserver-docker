# Edge Networking and Cloudflare

How internet-facing traffic reaches the stack.

## Model

- Every host runs Traefik. The public edges are [remoteserver](../compose/remoteserver.yml)
  and [remoteserver2](../compose/remoteserver2.yml). Only `remoteserver` runs CrowdSec.
- Other machines stay private on the LAN and are reached internally or through
  Tailscale.
- Cloudflare is the internet-facing shield: public DNS records are proxied
  (orange cloud), and origin IPs are never published.

## Rules

- Publish only the ports the edge needs, by default `80` and `443`. Do not
  publish public ports from other hosts.
- Route public services through Traefik ([`apps/traefik.yml`](../apps/traefik.yml))
  instead of exposing container ports.
- CrowdSec reads Traefik's access log, so keep access logging enabled.

## Middleware placement

Select middleware in the app's Compose labels. Keep simple, single-app
overrides there too. Use the [file provider](../configs/traefik3/rules/)
for shared policies and nested plugin settings. Group an app's chain and
its helpers in one file so [ordered rewrites](../configs/traefik3/rules/chain-silverbullet.yml)
stay readable and [Docker and file routers](../configs/traefik3/rules/chain-pocket-id.yml)
can share one definition.

## Browser policies

Choose one owner for each route's CSP. The usual web chains apply the
[shared policy](../configs/traefik3/rules/middlewares-csp.yml). For a
route-specific policy, pair it with the matching base chain as in
[Filestash](../apps/filestash.yml). Use a `no-proxy-csp` chain when an app
supplies nonces or needs its own policy, as in [Readeck](../apps/readeck.yml).
Check the actual response because the app may send no policy. Switching to
this chain also selects a different [browser header preset](../configs/traefik3/rules/middlewares-secure-headers.yml).

[Device permissions](../configs/traefik3/rules/middlewares-secure-headers.yml)
control which origins can request hardware access. Grant them only to routes
that use those devices. Run the [offline header test](../scripts/traefik-headers-test.sh)
with Docker Compose and `jq` after editing the rules. [Refresh the homelab
map](filestash/README.md#private-artifact-sites) after changing assignments.

### Rolling out chain changes

Deploy shared rules before the routers that use them. Keep old chain names
until both Docker labels and host rules have migrated. **Roll back in reverse
order.** Restore the previous labels and host rules while the aliases are
still available, then restore the previous shared rules. Traefik disables
routers that reference a missing middleware.

Check the affected routers in the Traefik dashboard after the reload. Git
can replace the [individually mounted host file](../apps/traefik.yml) while
Traefik still sees the old copy. If the mounted rules differ from the
checkout, recreate Traefik on that host before retiring the alias.

## Public Service Checklist

- Add routing labels in the target app compose fragment.
- Ensure the DNS record is proxied in Cloudflare.
- Confirm the service is reachable through its Traefik hostname.
- Confirm no extra direct public port is exposed for that service.
