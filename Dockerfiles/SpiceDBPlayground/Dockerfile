# syntax=docker/dockerfile:1.26@sha256:ecfaec9ed6d810b56388c508f4121597bfbba70d41a6dfeee4d8cad5f295fc32
ARG IMAGE_VERSION=v0.4.1
# The Monaco release the page asks its CDN for: patches/monaco-from-image.sh
# stops the build when the page names another.
ARG MONACO_VERSION=0.55.1

FROM alpine:3.23.7@sha256:ff7f0c727dd796aa36787bfcd9a64bf35a6ce72a73451b3359fde849b6703d63 AS monaco

ARG MONACO_VERSION
ADD --checksum=sha256:eec3721fb6b1dc5a0bd1a73e38a5eb5d0c3791af684f7d2571efb90ad8634871 \
    https://registry.npmjs.org/monaco-editor/-/monaco-editor-${MONACO_VERSION}.tgz /monaco.tgz
RUN tar -xzf /monaco.tgz -C /tmp && mv /tmp/package/min/vs /vs

FROM ghcr.io/authzed/spicedb-playground:${IMAGE_VERSION}@sha256:cd4944f8932ff3edbb299730a7aa4854808b9d888867a3ddcbf11606167d4465

ARG MONACO_VERSION
COPY --from=monaco /vs /usr/share/nginx/html/monaco/vs
RUN --mount=type=bind,source=patches,target=/patches \
    set -e; for patch in /patches/*.sh; do sh "$patch" /usr/share/nginx/html; done
