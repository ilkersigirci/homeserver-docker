# Egress Control

Controlled outbound HTTP(S) for Traefik-backed Docker apps. The proxy is parked
in [`apps-not-used/egress-proxy.yml`](../apps-not-used/egress-proxy.yml); move it
into `apps/` and include it in the target host before enabling it.

## Model

- `app_internal` is the backend network for routed apps and has no direct egress.
- `egress-proxy` (Squid) joins `app_internal` and the `egress` network, and is
  the only way out.
- `egress-proxy-test` checks a client's proxy environment and that direct egress
  is denied.

## App Rules

- Put proxied apps on `app_internal`, and set `traefik.docker.network: "app_internal"`.
- Set lowercase `http_proxy`, `https_proxy` and `no_proxy`, as in
  [`apps-not-used/presenton.yml`](../apps-not-used/presenton.yml).
- Add allowed hosts to `configs/egress-proxy/allow-domains.txt`. Add IP
  exceptions to `configs/egress-proxy/allow-ips.txt` only when needed.
- Keep one shared allowlist per trust class; use Squid auth if apps need
  different allowlists.
- Squid enforces destination host, IP, and port; it cannot enforce HTTPS paths
  without TLS interception.

## Out Of Scope

- Host-network, macvlan, DNS, Syncthing, torrent/download, and monitoring-exporter egress.
- Browser CDN controls; use Traefik CSP middleware instead.
- Global `DOCKER-USER`/nftables deny policy until per-host exceptions are documented.

## Validation

Run from the target host after deployment:

```bash
COMPOSE_PROFILES=core,testing docker compose --env-file .env -f "compose/$MY_HOSTNAME.yml" up -d egress-proxy
COMPOSE_PROFILES=core,testing docker compose --env-file .env -f "compose/$MY_HOSTNAME.yml" run --rm egress-proxy-test
docker exec -u proxy egress-proxy tail -n 80 /var/log/squid/access.log
```

Expected:

- Allowed domain succeeds through Squid with `proxy_used=1`.
- Direct no-proxy domain check fails.
- Denied domain/IP checks fail through Squid and appear in `access.log`.
- Allowed IP checks skip unless `ALLOWED_HTTP_IP_URL` or `ALLOWED_HTTPS_IP_URL` is set.
