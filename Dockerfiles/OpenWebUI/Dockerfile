ARG IMAGE_VERSION=v0.14.3-slim
FROM ghcr.io/open-webui/open-webui:${IMAGE_VERSION}@sha256:89dc128359c27d7380dc6096b03a53d3a5e9740289e859086b25acd1a3762b47 AS upstream

# Rebuild only the workspace and chat client, keeping the matching release's
# offline Pyodide packages and public notices.
FROM --platform=$BUILDPLATFORM node:22-alpine3.22@sha256:cd7807368cf24826297cbad5dca1a44972ccfd770647db52a8c7589eb4599ac8 AS frontend
ARG IMAGE_VERSION
ARG SOURCE_VERSION=v0.14.3
WORKDIR /ui
ADD --checksum=sha256:7c1e6c4295e036f2e130a3c5cc683b5808c30f0cf93693a569b5f13921c22d01 \
    https://codeload.github.com/open-webui/open-webui/tar.gz/refs/tags/${SOURCE_VERSION} /tmp/source.tar.gz
RUN test "${SOURCE_VERSION}-slim" = "${IMAGE_VERSION}" \
    && apk add --no-cache git patch \
    && tar -xzf /tmp/source.tar.gz --strip-components=1 \
    && rm /tmp/source.tar.gz
RUN --mount=type=cache,target=/root/.npm \
    ONNXRUNTIME_NODE_INSTALL_CUDA=skip CYPRESS_INSTALL_BINARY=0 npm ci --force --no-fund --no-audit
COPY --from=upstream /app/build/pyodide/ static/pyodide/
RUN --mount=type=bind,source=frontend/patches,target=/tmp/open-webui-patches \
    set -eu; \
    for patch_file in /tmp/open-webui-patches/*.patch; do \
      patch --batch --forward --fuzz=0 --no-backup-if-mismatch -p1 < "${patch_file}"; \
    done
COPY frontend/src/ src/
RUN npm run crypto:verify \
    && node --max-old-space-size=12288 node_modules/vite/bin/vite.js build \
    && find build -type f -name '*.map' -delete
RUN --mount=type=bind,source=frontend/tests,target=/ui/tests \
    node_modules/.bin/vitest run --dir tests --pool=threads --poolOptions.threads.singleThread

FROM upstream AS backend
RUN --mount=type=bind,source=backend/patches,target=/tmp/open-webui-patches \
    set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends patch; \
    for patch_file in /tmp/open-webui-patches/*.patch; do \
      patch --batch --forward --fuzz=0 --no-backup-if-mismatch -p1 < "${patch_file}"; \
    done; \
    apt-get purge -y --auto-remove patch; \
    rm -rf /var/lib/apt/lists/*
# Keep Python packages read-only for the group regardless of the builder's umask.
COPY --chmod=u=rwX,go=rX backend/src/ /app/backend/

# Importing Open WebUI writes its database, static assets, and bytecode; keep
# them out of the image.
RUN --mount=type=bind,source=backend/tests,target=/tmp/open-webui-tests \
    set -eux; \
    export DATA_DIR=/tmp/open-webui-build-check WEBUI_SECRET_KEY=build-check PYTHONDONTWRITEBYTECODE=1; \
    export STATIC_DIR="${DATA_DIR}/static"; \
    mkdir -p "${STATIC_DIR}"; \
    python -m unittest discover -s /tmp/open-webui-tests -v; \
    rm -rf "${DATA_DIR}"

FROM backend AS runtime
RUN rm -rf /app/build
COPY --from=frontend /ui/build /app/build
