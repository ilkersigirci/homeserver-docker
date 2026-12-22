# syntax=docker/dockerfile:1.26@sha256:ecfaec9ed6d810b56388c508f4121597bfbba70d41a6dfeee4d8cad5f295fc32
ARG IMAGE_VERSION=v1.58.0

FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS go

# The official release. It stays the last image named in this file: that is
# the one Renovate follows.
FROM authzed/spicedb:${IMAGE_VERSION}@sha256:feab2085c5ec158c80affc97e150f0a02342bf1a06a6acb7e50bd7bfb9e0d705 AS spicedb

FROM go AS build

WORKDIR /src
ENV CGO_ENABLED=0

COPY src/go.mod src/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY src/ ./
# The tests ask the API with this release's own SpiceDB behind it, and hold
# the image's removal check.
COPY --from=spicedb /usr/local/bin/spicedb /usr/local/bin/spicedb
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    test -z "$(gofmt -l .)" \
    && go vet ./... \
    && go test -count=1 ./... \
    && go build -trimpath -ldflags="-s -w" -o /authzen-spicedb .

FROM spicedb

COPY --from=build /authzen-spicedb /usr/local/bin/authzen-spicedb
