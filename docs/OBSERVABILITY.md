# Observability and OpenTelemetry

## Topology

Each machine sends telemetry to its own agent. All agents forward to Grafana
LGTM on `nas`. Set the shared gateway in the vault to the NAS TLS gRPC route.
Override it on `nas` with the service's internal gRPC endpoint.
[LGTM service and routes](../apps/grafana-lgtm.yml)

Register the Grafana login callback in Pocket ID using the Grafana root URL
with `/login/generic_oauth` appended. Hatchet stays on `coding`, so the NAS
must be able to reach its [metrics port](../apps/hatchet.yml).

Traefik and LiteLLM wait for their local collector at Compose startup. Its
healthcheck validates the local configuration, so a gateway outage does not
block startup. The agent queues accepted telemetry on disk and retries until
the gateway returns. Data can be lost if the queue fills or if replayed data
exceeds Loki's default age limit or the
[Prometheus window](../configs/grafana-lgtm/prometheus/default.yaml).
[Collector service](../apps/otel-collector-agent.yml) and
[export settings](../configs/otel-collector/otelcol-agent-config.yaml)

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

A backend process that exits stops the whole container, and Docker restarts it.
The container log names the backend and its exit status.

Preserve `/data/pyroscope/metastore` and its WAL and snapshots across restarts;
Pyroscope replays the existing state without resetting profile storage.

## Service Onboarding Checklist

- Host processes and containers using host networking send OTLP over IPv4
  loopback. Containers on the agent's Docker network use its service name.
  [Agent network and port bindings](../apps/otel-collector-agent.yml)
- Copy the OTLP client settings and, if the service joins request traces, the
  Traefik router's opt-in tracing label. [LiteLLM example](../apps/litellm.yml)
- Verify telemetry appears in the configured backend dashboards, logs or traces.
