# Multi-stage build for minimal final image
FROM golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder

# Install git (required for go install)
RUN apk add --no-cache git ca-certificates

# Create non-root user for build
RUN adduser -D -s /bin/sh appuser

# Set working directory
WORKDIR /build

# Install Scotty from source
RUN go install go.uploadedlobster.com/scotty@latest

# Final minimal image
FROM alpine:latest@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc

# Install ca-certificates and shadow (for usermod/groupmod)
RUN apk --no-cache add ca-certificates shadow su-exec

# Create default group and user
RUN addgroup -g 1000 -S appgroup && \
    adduser -u 1000 -G appgroup -S -s /bin/sh appuser

# Copy the binary from builder stage
COPY --from=builder /go/bin/scotty /usr/local/bin/scotty

# Copy entrypoint script
COPY entrypoint.sh /entrypoint.sh

# Make entrypoint executable
RUN chmod +x /entrypoint.sh

# Set environment variables with defaults
ENV PUID=1000
ENV PGID=1000

# Set the entrypoint
ENTRYPOINT ["/entrypoint.sh"]

# Default command (show help)
CMD ["scotty", "--help"]

# Set the entrypoint
ENTRYPOINT ["scotty"]

# Default command (show help)
CMD ["--help"]
