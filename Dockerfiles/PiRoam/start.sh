#!/bin/sh
set -eu
umask 077

# Keep provider keys in tmpfs, outside Roam's persisted home and child environments.
# Roam terminals run as this user and can still read the files.
printf '%s' "$AIGATEWAY_API_KEY" > /run/gateway-key
printf '%s' "$CLAUDE_CODE_OAUTH_TOKEN" > /run/claude-token
unset AIGATEWAY_API_KEY CLAUDE_CODE_OAUTH_TOKEN

node /opt/pi-roam/configure.mjs

# Roam prints a one-time owner link on stdout. Keep it out of Docker logs.
exec pi-roam server --host 0.0.0.0 --public-host "$PI_ROAM_PUBLIC_HOST" >/dev/null
