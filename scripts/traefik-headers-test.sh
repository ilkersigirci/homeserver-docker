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
  def router($name; $rule): {
    rule: $rule,
    service: "ping@internal",
    middlewares: ($labels["traefik.http.routers.\($name)-rtr.middlewares"] | split(",")
      | map(select(endswith("@file"))) + ["upstream"])
  };
  ["office", "filestash", "filestash-files", "filestash-html", "filestash-sites", "readeck", "open-webui"] |
  map({key: ., value: router(.; "Host(`\(.)`)")}) | from_entries |
  # The Drive routers also run with their own rules. Every variable becomes "x".
  . + (["filestash", "filestash-files", "filestash-html"] | map({key: "drive-\(.)", value: (
    router(.; $labels["traefik.http.routers.\(.)-rtr.rule"] | gsub("\\$[A-Z_]+"; "x"))
    + {priority: ($labels["traefik.http.routers.\(.)-rtr.priority"] // "0" | tonumber)})}) | from_entries) |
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

# The Drive rules pick the policy of a stored file: route PATH EXPECTED [WGET-OPTION...]
route() {
  echo "Testing route $1"
  path=$1 want=$2
  shift 2
  response=$(wget -T 2 -S -O /dev/null --header 'Host: drive.x' "$@" "http://127.0.0.1:8080$path" 2>&1) || true
  echo "$response" | grep -Fq "$want"
}
frame='--header Sec-Fetch-Dest:iframe --header Sec-Fetch-Site:same-origin'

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
  echo "$response" | grep -Fq 'frame-src https://drive.nas.example.test/api/files/cat https://drive.nas.example.test/api/wopi/iframe https://office.nas.example.test;'
  echo "$response" | grep -Fq "style-src 'self' 'unsafe-inline' blob:; img-src 'self' data: https: blob:; font-src 'self' data: blob:;"
  check filestash-files "script-src 'none';" "" 1
  check filestash-html "sandbox allow-scripts; default-src 'none'; form-action 'none'; base-uri 'none'; script-src 'unsafe-inline';" "" 1
  check filestash-sites "sandbox allow-scripts;" "" 0
  check readeck "script-src 'nonce-app'" "" 1
  check open-webui "script-src 'nonce-app'" self 0
  check legacy "script-src 'nonce-app'" "" 1
  route '/api/files/cat?path=a.html&render=sandbox' 'sandbox allow-scripts;' $frame
  echo "$response" | grep -Fiq 'Cache-Control: private, no-store'
  echo "$response" | grep -Fiq 'Referrer-Policy: no-referrer'
  route '/api/files/cat?path=a.html&render=sandbox' "script-src 'none';"
  route '/api/files/cat?path=a.html' "script-src 'none';" $frame
  route '/api/files/cat?path=a.html&render=sandbox' "script-src 'none';" --header Sec-Fetch-Dest:document --header Sec-Fetch-Site:same-origin
  route '/api/files/cat?path=a.html&render=sandbox' "script-src 'none';" --header Sec-Fetch-Dest:iframe --header Sec-Fetch-Site:cross-site
  route '/api/files/cat?path=a.html&render=sandbox' "script-src 'none';" $frame --post-data=x
  route '/api/files/cat?path=a.html&render=sandbox&share=s' "script-src 'none';" $frame
  route '/api/files/cat?path=a.html&render=sandbox&authorization=t' "script-src 'none';" $frame
  route '/api/wopi/files/id/contents' "script-src 'none';"
  route '/s/share/a.html' "script-src 'none';"
  route '/s/share' "script-src 'self' 'unsafe-inline' data:;"
  route '/s/x/a.html' '404 Not Found'
  route '/files/?next=%2F' "script-src 'self' 'unsafe-inline' data:;"
  for path in '/api/files%2Fcat?path=a.html' '/s/share%2fa.html' '/public%2Fshare/a.html' '/s/share/..%2Fx/a.html'; do
    route "$path" '404 Not Found'
  done
  kill "$pid"
  wait "$pid"
done
SH
