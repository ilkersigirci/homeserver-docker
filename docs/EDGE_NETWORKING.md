# Edge Networking and Cloudflare

How internet-facing traffic reaches the stack.

## Model

- `remoteserver` and `remoteserver2` are the only public edge machines, and the
  only hosts running CrowdSec. Every host runs Traefik for its own services, but
  only the edge Traefik is reachable from the internet.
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

## Public Service Checklist

- Add routing labels in the target app compose fragment.
- Ensure the DNS record is proxied in Cloudflare.
- Confirm the service is reachable through its Traefik hostname.
- Confirm no extra direct public port is exposed for that service.
