#!/bin/sh
# Exercise the actual file provider offline, including both CrowdSec branches.
set -eu
cd "$(dirname "$0")/.."

# Use Compose's actual assignments without loading .env. Only the selected
# @file middleware names go into the isolated test routers.
model=$(docker compose --env-file /dev/null -f compose/nas.yml --profile '*' config \
  --no-interpolate --no-normalize --no-consistency --no-env-resolution --format json)
image=$(printf '%s' "$model" | jq -er '.services.traefik.image')
routers=$(printf '%s' "$model" | jq -ec '
  [.services[].labels] | add as $labels |
  ["office", "filestash", "filestash-files", "filestash-sites", "readeck", "open-webui"] |
  map(. as $name |
    ($labels["traefik.http.routers.\($name)-rtr.middlewares"] | split(",")) as $chain |
    {key: $name, value: {
      rule: "Host(`\($name)`)",
      service: "ping@internal",
      middlewares: ($chain | map(select(endswith("@file"))) + ["upstream"])
    }}
  ) | from_entries |
  .legacy = {
    rule: "Host(`legacy`)", service: "ping@internal",
    middlewares: ["chain-tinyauth-relaxed@file", "upstream"]
  }')
docker run --rm --network none -i --entrypoint sh -e ROUTERS="$routers" \
  -v "$PWD/configs/traefik3/rules:/rules:ro" "$image" -eu <<'SH'
export DOMAINNAME=nas.example.test BASE_DOMAINNAME=example.test
mkdir /test
cd /test
cp /rules/chain-*.yml /rules/middlewares-csp.yml /rules/middlewares-secure-headers.yml /rules/middlewares-rate-limit.yml .
# Stand-ins mark requests that traversed the external plugins and Tinyauth.
cat >routes.yml <<'EOF'
http:
  middlewares:
    middlewares-cf-real-ip:
      headers: {customResponseHeaders: {X-IP: restored}}
    middlewares-crowdsec-bouncer:
      headers: {customResponseHeaders: {X-Edge: checked}}
    middlewares-tinyauth:
      headers: {customResponseHeaders: {X-Auth: checked}}
    upstream:
      headers:
        customResponseHeaders:
          Content-Security-Policy: "script-src 'nonce-app'"
          Content-Security-Policy-Report-Only: "default-src 'self'"
EOF
printf '  routers: %s\n' "$ROUTERS" >>routes.yml

trap 'if [ "$?" -ne 0 ]; then printf "%s\n" "${response:-No response from Traefik}" >&2; fi' EXIT

get_headers() {
  wget -T 2 -S -O /dev/null --header "Host: $1" http://127.0.0.1:8080/ping 2>&1
}

check() {
  echo "Testing $1"
  response=$(get_headers "$1")
  test "$(echo "$response" | grep -ic 'Content-Security-Policy:')" = 1
  echo "$response" | grep -i 'Content-Security-Policy:' | grep -Fq "$2"
  echo "$response" | grep -Fiq "Content-Security-Policy-Report-Only: default-src 'self'"
  echo "$response" | grep -Fiq "Permissions-Policy: camera=($3), microphone=($3)"
  case "$1" in
    readeck|open-webui|legacy)
      echo "$response" | grep -Fiq 'Strict-Transport-Security: max-age=31536000; includeSubDomains; preload'
      echo "$response" | grep -Fiq 'Cross-Origin-Opener-Policy: same-origin-allow-popups'
      ;;
    *)
      echo "$response" | grep -Fiq 'Strict-Transport-Security: max-age=63072000; includeSubDomains; preload'
      test "$(echo "$response" | grep -ic 'Cross-Origin-Opener-Policy:')" = 0
      ;;
  esac
  test "$(echo "$response" | grep -ic 'X-Auth: checked')" = "$4"
  test "$(echo "$response" | grep -ic 'X-Edge: checked')" = "$edge"
  test "$(echo "$response" | grep -ic 'X-IP: restored')" = "$edge"
}

for edge in 0 1; do
  echo "Testing with edge protection $edge"
  if [ "$edge" = 1 ]; then export CROWDSEC_TRAEFIK_BOUNCER_API_KEY=test; fi
  traefik --providers.file.directory=/test --providers.file.watch=false \
    --entrypoints.test.address=127.0.0.1:8080 --ping.manualrouting=true \
    --global.checknewversion=false --global.sendanonymoususage=false --log.level=ERROR &
  pid=$!
  for attempt in $(seq 1 50); do
    get_headers office >/dev/null && break
    sleep 0.1
  done
  check office "frame-src 'self' https://*.example.test;" "" 1
  check filestash "form-action 'self' https://office.nas.example.test;" "" 1
  check filestash-files "script-src 'none';" "" 1
  check filestash-sites "sandbox allow-scripts;" "" 0
  check readeck "script-src 'nonce-app'" "" 1
  check open-webui "script-src 'nonce-app'" self 0
  check legacy "script-src 'nonce-app'" "" 1
  kill "$pid"
  wait "$pid"
done
SH
