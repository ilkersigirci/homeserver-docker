# The upstream commit to build. The runtime at the end must be the same one.
ARG IMAGE_VERSION=d9ccd0a6e438cb124d1b5a68fb6d9b959663e642

FROM golang:1.27-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS source
WORKDIR /src

RUN apt-get update && apt-get install -y --no-install-recommends \
    brotli unzip libjpeg-dev libtiff-dev libpng-dev libwebp-dev libraw-dev libheif-dev libgif-dev libvips-dev \
    libavcodec-dev libavdevice-dev libavfilter-dev libavformat-dev libswresample-dev libswscale-dev libavutil-dev \
    && rm -rf /var/lib/apt/lists/*

# The checkout comes without its Git folder. BUILD_REF is set at link time.
ARG IMAGE_VERSION
ADD https://github.com/mickael-kerjean/filestash.git#${IMAGE_VERSION} .
RUN go generate ./server/...

# Filestash personal-use plugins by Mickael Kerjean (CC BY-NC 4.0).
ADD --checksum=sha256:574b44779500342f391b21d438ec3d4a549453dce677621840acd2cb4042edf5 https://downloads.filestash.app/latest/plugins/plg_gateway_sftp.zip /tmp/sftp.zip
ADD --checksum=sha256:a652fe04ea0e856a367a2dcbe3c7b911e696b3090230a95cfd01e1696d1b660f https://downloads.filestash.app/latest/plugins/plg_backend_virtualfs.zip /tmp/vfs.zip
# Leave deletion, moves and cross-backend transfers out of the VFS.
RUN mkdir -p filestash-enterprise/plugins && cd filestash-enterprise/plugins && \
    unzip -q /tmp/sftp.zip && \
    unzip -q /tmp/vfs.zip '*/LICENSE' '*/index.go' '*/index_ls.go' '*/index_cat.go' \
        '*/index_mkdir.go' '*/index_save.go' '*/utils.go' '*/index_test.go'

# Filestash bundles epub.js 0.3.88, which ignores its reader's allowScriptedContent and runs a book's scripts as Drive.
ADD --checksum=sha256:180b33059ca15e2b4f129eb7fef6cae0bf6005c02af5194d13e5cb48378d538f https://registry.npmjs.org/epubjs/-/epubjs-0.3.93.tgz /tmp/epubjs.tgz
# Stop when Filestash's own copy honours the option or its reader no longer sets it.
RUN ! grep -q allowScriptedContent public/assets/lib/vendor/epub/epub.min.js && \
    grep -q "allowScriptedContent: false" public/assets/pages/viewerpage/application_ebook.js && \
    tar -xzf /tmp/epubjs.tgz -C /tmp package/dist/epub.min.js package/license && \
    cp /tmp/package/dist/epub.min.js public/assets/lib/vendor/epub/epub.min.js

# A frontend checkout takes the same epub.js: docker build --target epubjs --output.
FROM scratch AS epubjs
COPY --from=source /src/public/assets/lib/vendor/epub/epub.min.js /

FROM source AS build
# Resolve the extra plugins alongside Filestash without editing its module or replacements.
COPY backend/deps/ deps/
COPY backend/go.work.sum ./
RUN go work init . ./deps

# Filestash's build-time configuration adapter replaces pkg/config/config_state.go.
COPY backend/src/ server/
COPY backend/patches/ /tmp/backend/
RUN git apply /tmp/backend/*.patch

# The image plugins link static archives with GNU ld's -l:filename syntax.
ENV CGO_LDFLAGS_ALLOW="-l:lib[a-zA-Z0-9+.]+[.]a"
RUN --mount=type=cache,target=/root/.cache/go-build \
    go test -tags fts5 ./server/pkg/config ./server/pkg/files ./server/plugin/plg_authenticate_openid \
    ./server/plugin/plg_backend_gdrive ./server/plugin/plg_backend_local ./filestash-enterprise/plugins/plg_backend_virtualfs \
    ./server/plugin/plg_sftp_keys ./server/plugin/plg_editor_wopi ./server/plugin/plg_application_shares \
    ./server/plugin/plg_middleware_transfer ./server/plugin/plg_tracer_opentelemetry \
    ./server/plugin/plg_widget_recent ./server/plugin/plg_handler_mcp ./server/plugin/plg_handler_site \
    ./server/plugin/plg_search_local

ARG ENABLE_FILE_MANAGER_EXTENSIONS=true
COPY frontend/src/ public/assets/
COPY frontend/patches/ /tmp/frontend/
RUN git apply /tmp/frontend/login.patch /tmp/frontend/pwa.patch /tmp/frontend/admin-*.patch \
        /tmp/frontend/html-viewer.patch /tmp/frontend/compact-list.patch && \
    if [ "$ENABLE_FILE_MANAGER_EXTENSIONS" = true ]; then \
        git apply /tmp/frontend/file-actions.patch /tmp/frontend/sidebar.patch /tmp/frontend/search.patch; \
    fi
# Filestash keys asset URLs and bundle caches by BUILD_REF. Fingerprint the
# patched files before compression so gzip timestamps cannot change the key.
RUN find public -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -c1-12 > /tmp/assets-ref && \
    make -C public compress
RUN --mount=type=cache,target=/root/.cache/go-build \
    go build -tags fts5 -ldflags="-s -w -X github.com/mickael-kerjean/filestash/server/pkg/env.BUILD_REF=${IMAGE_VERSION}-$(cat /tmp/assets-ref)" \
    -o /filestash ./cmd/main.go

FROM machines/filestash:latest@sha256:8fe170ce7e7de06abf551a25707c874a296705d3a9540e4088beff5087a4720e
ARG IMAGE_VERSION
# Upstream's binary embeds its commit. Stop when it is not the one built here.
RUN grep -qa "${IMAGE_VERSION:?}" /app/filestash
COPY --from=build --chown=filestash:filestash /filestash /app/filestash
COPY --from=build /src/filestash-enterprise/plugins/plg_gateway_sftp/LICENSE /app/LICENSE.sftp
COPY --from=build /src/filestash-enterprise/plugins/plg_backend_virtualfs/LICENSE /app/LICENSE.virtualfs
COPY --from=build /tmp/package/license /app/LICENSE.epubjs
