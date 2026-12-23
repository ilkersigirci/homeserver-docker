# syntax=docker/dockerfile:1.25@sha256:0adf442eae370b6087e08edc7c50b552d80ddf261576f4ebd6421006b2461f12
# renovate: datasource=github-tags depName=BerriAI/litellm
ARG IMAGE_VERSION=1.115.0
ARG UPSTREAM_COMMIT=ef506e3adba5ac880e315514593d6fa479cfe146
# Upstream's in-container PgBouncer (LITELLM_PGBOUNCER_ENABLED), as pinned upstream.
ARG PGBOUNCER_VERSION=1.26.0
ARG PGBOUNCER_SHA256=afd25dd61ee6775d37b40629b87ce08736b3e6955f3057bb212e410fbf21c71d

FROM rust:1.98.0-slim-trixie@sha256:17d1ba895198f9934c6314ec5346a0d5115372f3243390c3d731e242f35c2f27 AS rust

FROM ghcr.io/astral-sh/uv:0.11.29-python3.13-trixie-slim@sha256:0b973c14a35cb0dc8fe63a2e8c9919fd797ac566de13090fcf0df4a6b3994b78 AS base
RUN apt-get update \
    && apt-get install -y --no-install-recommends bash openssl tzdata nodejs libsndfile1 libevent-2.1-7t64 \
    && rm -rf /var/lib/apt/lists/*

FROM base AS pgbouncer-build
ARG PGBOUNCER_VERSION
ARG PGBOUNCER_SHA256
ADD --checksum=sha256:${PGBOUNCER_SHA256} \
    https://www.pgbouncer.org/downloads/files/${PGBOUNCER_VERSION}/pgbouncer-${PGBOUNCER_VERSION}.tar.gz /tmp/pgbouncer.tar.gz
WORKDIR /build
RUN apt-get update \
    && apt-get install -y --no-install-recommends build-essential pkg-config libevent-dev libssl-dev \
    && tar xzf /tmp/pgbouncer.tar.gz --strip-components=1 \
    && ./configure --prefix=/usr/local --with-openssl=/usr \
    && make -j"$(nproc)" pgbouncer \
    && install -m 0755 pgbouncer /usr/local/bin/pgbouncer

FROM base AS source
ARG IMAGE_VERSION
ARG UPSTREAM_COMMIT
WORKDIR /app
ADD --checksum=${UPSTREAM_COMMIT} https://github.com/BerriAI/litellm.git#v${IMAGE_VERSION} /app
COPY scripts/strip_enterprise.py tests/verify_oss.py base-sources.sha256 patches/ /patches/
RUN apt-get update && apt-get install -y --no-install-recommends patch \
    && python3 /patches/strip_enterprise.py /app \
    && sha256sum -c /patches/base-sources.sha256 \
    && for p in /patches/permanent/*.patch /patches/temporary/*.patch; do \
        patch --batch --forward --fuzz=0 -p1 < "$p" || exit 1; \
    done \
    && python3 /patches/verify_oss.py /app

FROM --platform=$BUILDPLATFORM node:24.19-alpine3.24@sha256:d32cdf619f63fe0471182d08996dd516c6275bb5fd31ae06e55a570bd9e1ad43 AS ui-build
ENV NEXT_TELEMETRY_DISABLED=1 npm_config_fund=false npm_config_audit=false
WORKDIR /ui
COPY --from=source /app/litellm/ui/litellm-dashboard/package*.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --prefer-offline
COPY --from=source /app/litellm/ui/litellm-dashboard/ ./
COPY tests/verify_*.integration.test.tsx tests/
RUN npm run test:integration -- tests/verify_ \
    && npm run build

FROM base AS builder
WORKDIR /app
RUN apt-get update \
    && apt-get install -y --no-install-recommends build-essential libssl-dev npm
COPY --from=rust /usr/local/cargo /usr/local/cargo
COPY --from=rust /usr/local/rustup /usr/local/rustup
# SQLX_OFFLINE: the native module's sqlx queries compile from the checked-in
# .sqlx data, never against a database, as upstream builds them.
ENV CARGO_HOME=/usr/local/cargo RUSTUP_HOME=/usr/local/rustup SQLX_OFFLINE=true \
    UV_PROJECT_ENVIRONMENT=/app/.venv UV_LINK_MODE=copy \
    PATH="/app/.venv/bin:/usr/local/cargo/bin:${PATH}"
ARG UV_SYNC="uv sync --frozen --no-default-groups --no-editable \
    --extra proxy --extra proxy-runtime --extra extra_proxy --extra semantic-router \
    --extra saml --extra bedrock-realtime --python python3"
COPY --from=source /app/pyproject.toml /app/uv.lock ./
COPY --from=source /app/litellm/proxy-extras/pyproject.toml litellm/proxy-extras/
RUN --mount=type=cache,target=/root/.cache/uv ${UV_SYNC} --no-install-workspace
COPY --from=source /app/ ./
RUN rm -rf /app/litellm/proxy/_experimental/out
COPY --from=ui-build /ui/out/ litellm/proxy/_experimental/out/
ARG TARGETPLATFORM
# Upstream's knob for maturin build arguments; `--profile ci` selects upstream's
# unoptimized Rust profile for faster local builds.
ARG MATURIN_PEP517_ARGS=""
# Upstream's uv cache keys omit patched Python sources and the rebuilt dashboard.
# The cargo caches keep crate downloads and build output between builds, one
# per platform, since a multi-platform build runs both at once. Cargo judges
# workspace crates by mtime, and a cached source layer can be older than that
# output, so the touch rebuilds them from these sources; registry crates stay
# cached. The wheel leaves out litellm/runtime, which the backend and
# migrations components import from the installed package, as upstream's
# image does.
RUN --mount=type=cache,target=/root/.cache/uv \
    --mount=type=cache,id=litellm-cargo-registry-${TARGETPLATFORM},sharing=locked,target=/usr/local/cargo/registry \
    --mount=type=cache,id=litellm-cargo-git-${TARGETPLATFORM},sharing=locked,target=/usr/local/cargo/git \
    --mount=type=cache,id=litellm-cargo-target-${TARGETPLATFORM},sharing=locked,target=/app/litellm/rust/target \
    find litellm/rust -path litellm/rust/target -prune -o -type f -exec touch {} + \
    && ${UV_SYNC} --reinstall-package litellm \
    && cp -r litellm/runtime "$(python3 -c 'import sysconfig; print(sysconfig.get_path("purelib"))')/litellm/" \
    && XDG_CACHE_HOME=/opt/prisma/.cache PRISMA_BINARY_CACHE_DIR=/opt/prisma/binaries \
      prisma generate --schema=litellm/schema.prisma \
    && chmod +x litellm/deploy/docker/docker-entrypoint.sh \
    && mkdir -p /var/lib/litellm/ui /var/lib/litellm/assets \
    && cp -r litellm/proxy/_experimental/out/. /var/lib/litellm/ui/ \
    && cp litellm/proxy/logo.png /var/lib/litellm/assets/logo.png \
    && touch /var/lib/litellm/ui/.litellm_ui_ready

# One image for every component, like upstream's: docker-entrypoint.sh runs the
# proxy by default, or the component named by its first argument.
FROM base AS image
RUN apt-get update \
    && apt-get install -y --no-install-recommends nginx \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
ENV PATH="/app/.venv/bin:${PATH}" \
    PYTHONPATH=/app:/app/litellm-config \
    LITELLM_WORKER_STARTUP_HOOKS=upstream_model_metadata:install \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    HOME=/app \
    LITELLM_NON_ROOT=true \
    PRISMA_BINARY_CACHE_DIR=/opt/prisma/binaries \
    PRISMA_CLI_PATH=/opt/prisma/binaries/node_modules/.bin/prisma \
    PRISMA_CLI_QUERY_ENGINE_TYPE=binary \
    PRISMA_SKIP_POSTINSTALL_GENERATE=1 \
    PRISMA_HIDE_UPDATE_MESSAGE=1 \
    CHECKPOINT_DISABLE=1 \
    PRISMA_ENGINES_CHECKSUM_IGNORE_MISSING=1 \
    PRISMA_OFFLINE_MODE=true
COPY --from=builder /app/.venv /app/.venv
COPY --from=builder /app/litellm/deploy/docker/docker-entrypoint.sh /app/docker-entrypoint.sh
COPY --from=builder /app/litellm/schema.prisma /app/litellm/schema.prisma
COPY --from=builder /app/litellm/schema.prisma /app/schema.prisma
COPY --from=builder /app/litellm/runtime/gateway /app/gateway
COPY --from=builder /app/litellm/proxy/prisma_migration.py /app/litellm/proxy/prisma_migration.py
COPY --from=builder /opt/prisma /opt/prisma
COPY --from=builder /var/lib/litellm /var/lib/litellm
COPY --from=pgbouncer-build /usr/local/bin/pgbouncer /usr/local/bin/pgbouncer
COPY --from=source /app/litellm/ui/nginx.conf /etc/nginx/nginx.conf
COPY --from=source /app/litellm/ui/docker-entrypoint.d/40-litellm-runtime-config.sh /app/ui/docker-entrypoint.d/
COPY --from=source /app/LICENSE /app/LICENSE.litellm
COPY LICENSE.patches /app/LICENSE.patches
COPY src/ /app/litellm-config/
COPY tests/verify_*.py /tmp/litellm-checks/
# The non-root user (or any UID in group 0) writes only its home, the dashboard
# copy, runtime state, and the Prisma and migration packages, as upstream's
# image allows; chowning all of /app would copy the venv into another layer.
# Bytecode is precompiled as upstream's image does, since PYTHONDONTWRITEBYTECODE
# would otherwise make every process compile the proxy at startup.
RUN chmod -R a+rX /opt/prisma \
    && test -x /opt/prisma/binaries/node_modules/.bin/prisma \
    && test -f /opt/prisma/binaries/node_modules/prisma/build/index.js \
    && ls /opt/prisma/binaries/node_modules/@prisma/engines/query-engine-* > /dev/null \
    && python3 -c "from prisma.client import BINARY_PATHS; paths = list(BINARY_PATHS.query_engine.values()); assert paths and all(p.startswith('/opt/prisma/') for p in paths), paths" \
    && python3 -m compileall -q -j0 --invalidation-mode checked-hash \
        "$(python3 -c 'import sysconfig; print(sysconfig.get_path("purelib"))')" \
    && printf '%s\0' /tmp/litellm-checks/verify_*.py \
        | LITELLM_OFFLINE_MODE=true xargs -0 -n 1 -P "$(nproc)" sh -c \
            'out="$(python3 "$1" 2>&1)"; status=$?; printf "%s\n" "$out"; exit "$status"' check \
    && rm -rf /tmp/litellm-checks \
    && mkdir -p /app/.cache /var/run/litellm \
    && writable="/app/.cache /var/lib/litellm /var/run/litellm /var/log/nginx \
        $(python3 -c 'import os, prisma; print(os.path.dirname(prisma.__file__))') \
        $(python3 -c 'import os, litellm_proxy_extras; print(os.path.dirname(litellm_proxy_extras.__file__))')" \
    && chown 65532:0 /app \
    && chown -R 65532:0 $writable \
    && chmod -R g=u,g+w $writable
USER 65532:65532
RUN nginx -t
EXPOSE 4000/tcp 4001/tcp 3000/tcp
ENTRYPOINT ["/app/docker-entrypoint.sh"]

FROM image AS integration-test-tools
USER root
RUN --mount=type=cache,target=/root/.cache/uv \
    apt-get update \
    && apt-get install -y --no-install-recommends patch postgresql \
    && rm -rf /var/lib/apt/lists/* \
    && uv pip install --python /app/.venv/bin/python3 'pytest==9.2.0'

# Tests the image's proxy as its clients use it, then requires every temporary
# patch to be needed still (README.md#integration-tests).
FROM integration-test-tools AS integration-tests
COPY patches/temporary/ /litellm/patches/temporary/
COPY tests/integration/ /litellm/tests/integration/
RUN pytest /litellm/tests/integration \
    && python3 /litellm/tests/integration/audit.py

FROM image AS runtime
# Builds the image only when the integration tests pass; the mount adds nothing to it.
RUN --mount=type=bind,from=integration-tests,source=/litellm/tests/integration,target=/mnt true
