# syntax=docker/dockerfile:1.26@sha256:ecfaec9ed6d810b56388c508f4121597bfbba70d41a6dfeee4d8cad5f295fc32
# renovate: datasource=github-releases depName=authzed/playground
ARG IMAGE_VERSION=v0.4.1
# renovate: datasource=github-releases depName=authzed/spicedb
ARG SPICEDB_VERSION=v1.58.0
# renovate: datasource=github-releases depName=authzed/zed
ARG ZED_VERSION=v1.2.1

# Both the editor and terminal run an independent copy of SpiceDB.
FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS wasm
ARG ZED_VERSION
ARG SPICEDB_VERSION
WORKDIR /src
ADD --checksum=sha256:858f67504ff921eb603a3693537823e1e88b967d9b7f28ea365b8dfd8219e58a \
    https://codeload.github.com/authzed/zed/tar.gz/refs/tags/${ZED_VERSION} /zed.tar.gz
RUN tar -xzf /zed.tar.gz --strip-components=1
ENV GOTOOLCHAIN=local GOOS=js GOARCH=wasm
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod edit -require=github.com/authzed/spicedb@${SPICEDB_VERSION} \
    && go build -mod=mod -trimpath -ldflags="-s -w" -o /zed.wasm ./pkg/wasm \
    && test "$(go list -m -f '{{.Version}}' github.com/authzed/spicedb)" = "${SPICEDB_VERSION}" \
    && go build -mod=readonly -trimpath -ldflags="-s -w" -o /main.wasm github.com/authzed/spicedb/pkg/development/wasm

FROM --platform=$BUILDPLATFORM node:24.19-alpine3.24@sha256:d32cdf619f63fe0471182d08996dd516c6275bb5fd31ae06e55a570bd9e1ad43 AS frontend
ARG IMAGE_VERSION
WORKDIR /ui
ADD --checksum=sha256:7673716a4e397892ecf27b8ef48c9a1f6ebe17ade56a8377799369be8f98f8ab \
    https://codeload.github.com/authzed/playground/tar.gz/refs/tags/${IMAGE_VERSION} /tmp/playground.tar.gz
RUN tar -xzf /tmp/playground.tar.gz --strip-components=1 \
    && corepack enable pnpm
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile
# The examples submodule and WebAssembly LFS objects are absent from source tarballs.
ADD --checksum=sha256:d5d88bcc9f09d1eff325a82588771e0e9e46ad174f34f3cf34e73317c6bd264e \
    https://codeload.github.com/authzed/examples/tar.gz/1a189ba3101ffdc708eb7788fe87b56b4f7b3e3c /tmp/examples.tar.gz
RUN apk add --no-cache patch \
    && tar -xzf /tmp/examples.tar.gz -C examples --strip-components=1
ARG SPICEDB_VERSION
ARG ZED_VERSION
# These versions also invalidate cached WASM on upgrades.
RUN --mount=type=bind,source=patches,target=/patches \
    set -eu; \
    for file in /patches/*.patch; do patch --batch --forward --fuzz=0 -p1 < "$file"; done; \
    printf '{"spicedb":"%s","zed":"%s-spicedb-%s"}\n' "$SPICEDB_VERSION" "$ZED_VERSION" "$SPICEDB_VERSION" > src/wasm-config.json; \
    pnpm build; \
    rm -f build/assets/*.map; \
    mkdir -p build/monaco; \
    cp -r node_modules/monaco-editor/min/vs build/monaco/
COPY --from=wasm /main.wasm /zed.wasm build/static/
COPY --from=wasm /usr/local/go/lib/wasm/wasm_exec.js build/

FROM nginxinc/nginx-unprivileged:stable-alpine@sha256:f5116ed4606f3eb015dd4a8e28cb9b351476dc0ad4bc6e9f93b19cec130cdf03
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=frontend /ui/build/ /usr/share/nginx/html/
RUN command -v wget && nginx -t
