# Observability and OpenTelemetry

## Topology

- `grafana-lgtm` runs on `coding`, and every machine runs `otel-collector-agent`.
- Instrumented services send OTLP to their host's agent, which forwards it to the
  LGTM gateway.
- Set the gateway in the vault: on `coding`,
  `OTEL_COLLECTOR_GATEWAY_ENDPOINT=grafana-lgtm:4317` and
  `OTEL_COLLECTOR_GATEWAY_INSECURE=true`. Other hosts use
  `OTEL_COLLECTOR_GATEWAY_ENDPOINT=grafana-rpc.coding.ilkerflix.com:443` and
  `OTEL_COLLECTOR_GATEWAY_INSECURE=false`.

## LGTM Retention

- Metrics, logs, traces, and profiles all keep 30 days. Prometheus and Loki
  retention is set in `apps/grafana-lgtm.yml`, and Tempo and Pyroscope retention
  in their files under `configs/grafana-lgtm/`.
- Preserve `/data/loki/compactor`, which holds pending deletion markers.
- Cleanup is asynchronous: Prometheus removes expired whole blocks, and Loki
  deletes marked chunks after its default two-hour delay.

## LGTM Readiness

The container healthcheck covers every backend, so a failure in any one makes
the whole container unhealthy. To find the failing backend, run the individual
checks from `apps/grafana-lgtm.yml` with `docker exec`.

Preserve `/data/pyroscope/metastore` and its WAL and snapshots across restarts;
Pyroscope replays the existing state without resetting profile storage.

## Service Onboarding Checklist

- Copy the OTLP environment from an instrumented service such as
  [`apps/litellm.yml`](../apps/litellm.yml). Services outside `t3_proxy` use
  `http://<host LOCAL_STATIC_IP>:4317`, or `:4318` for HTTP.
- Ensure `otel-collector-agent` is included on that host.
- Traefik tracing is opt-in. If the service's requests join application traces,
  set `traefik.http.routers.<router>.observability.tracing: "true"`.
- Verify telemetry appears in the configured backend dashboards, logs or traces.
