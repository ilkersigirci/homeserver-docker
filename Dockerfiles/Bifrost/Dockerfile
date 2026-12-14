# syntax=docker/dockerfile:1.26@sha256:ecfaec9ed6d810b56388c508f4121597bfbba70d41a6dfeee4d8cad5f295fc32
# renovate: datasource=github-tags depName=maximhq/bifrost
ARG IMAGE_VERSION=v2.9.0
ARG UPSTREAM_COMMIT=0b3f2a6bef7a6fe52f31fd7a7bde524d96a9492e

FROM alpine:3.23.7@sha256:ff7f0c727dd796aa36787bfcd9a64bf35a6ce72a73451b3359fde849b6703d63 AS source

ARG IMAGE_VERSION
ARG UPSTREAM_COMMIT
WORKDIR /src

# Pin the official release source by tag and commit so builds are reproducible.
ADD --checksum=${UPSTREAM_COMMIT} https://github.com/maximhq/bifrost.git#transports/${IMAGE_VERSION} .

COPY base-sources.sha256 oidc.patch /patches/
COPY src/ /patches/src/
# src/ only adds files: stop if upstream starts shipping one of the same name.
RUN apk add --no-cache patch \
    && sha256sum -c /patches/base-sources.sha256 \
    && patch --batch --forward --fuzz=0 -p1 < /patches/oidc.patch \
    && for file in /patches/src/*.go; do \
      target="transports/bifrost-http/handlers/${file##*/}"; \
      [ ! -e "$target" ] && cp "$file" "$target" || exit 1; \
    done

# The stages below follow upstream's transports/Dockerfile.
FROM node:25-alpine3.23@sha256:bdf2cca6fe3dabd014ea60163eca3f0f7015fbd5c7ee1b0e9ccb4ced6eb02ef4 AS ui-build

WORKDIR /app

COPY --from=source /src/ui/package.json /src/ui/package-lock.json ./
RUN npm ci

COPY --from=source /src/ui/ ./
RUN npm run build-enterprise

FROM golang:1.27.4-alpine3.24@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build

ARG IMAGE_VERSION
# The OIDC library oidc.go adds to upstream's modules.
ARG GO_OIDC_VERSION=v3.22.0
WORKDIR /app

RUN apk add --no-cache gcc musl-dev sqlite-dev binutils binutils-gold

# Upstream builds transports/ alone, against the published core and plugin modules.
ENV CGO_ENABLED=1 GOOS=linux GOWORK=off

COPY --from=source /src/transports/ ./
COPY --from=ui-build /app/out ./bifrost-http/ui

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    go get "github.com/coreos/go-oidc/v3@${GO_OIDC_VERSION}" \
    && go test -trimpath -tags sqlite_static ./bifrost-http/handlers \
      -run '^(TestOIDC|TestIsAuthEnabled)' -count=1 \
    && go build -trimpath -tags sqlite_static \
      -ldflags="-w -s -X main.Version=${IMAGE_VERSION} -extldflags '-static'" \
      -o /app/main ./bifrost-http

FROM alpine:3.23.7@sha256:ff7f0c727dd796aa36787bfcd9a64bf35a6ce72a73451b3359fde849b6703d63

ARG IMAGE_VERSION
ARG UPSTREAM_COMMIT
LABEL org.opencontainers.image.version="${IMAGE_VERSION}" \
      org.opencontainers.image.revision="${UPSTREAM_COMMIT}" \
      org.opencontainers.image.source="https://github.com/maximhq/bifrost"

WORKDIR /app

ENV APP_PORT=8080 \
    APP_HOST=0.0.0.0 \
    LOG_LEVEL=info \
    LOG_STYLE=json \
    APP_DIR=/app/data \
    GOGC="" \
    GOMEMLIMIT=""

# Upstream's ownership and modes; chowning before the copy keeps the binary in one layer.
RUN apk upgrade --no-cache \
    && apk add --no-cache musl libgcc ca-certificates zlib \
    && adduser -D -s /bin/sh appuser \
    && mkdir -p "$APP_DIR/logs" \
    && chown -R appuser:appuser /app \
    && chown -R appuser:0 "$APP_DIR" \
    && chmod -R g=rwX "$APP_DIR"

COPY --from=build --chown=appuser:appuser --chmod=0755 /app/main /app/docker-entrypoint.sh ./
USER 1000:0

VOLUME ["/app/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD wget -q -O /dev/null "http://127.0.0.1:${APP_PORT}/health" || exit 1

ENTRYPOINT ["/app/docker-entrypoint.sh"]
CMD ["/app/main"]
