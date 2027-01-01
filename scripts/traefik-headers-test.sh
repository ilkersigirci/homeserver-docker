#!/bin/sh
# Exercise the actual file provider offline, including both CrowdSec branches.
set -eu
cd "$(dirname "$0")/.."

# Keep the Compose rules, priorities and file middleware. Use fixture values
# for the host and both shares so the tests never need .env.
domain=nas.example.test
model=$(docker compose --env-file /dev/null -f compose/nas.yml --profile '*' config \
  --no-interpolate --no-normalize --no-consistency --no-env-resolution --format json)
image=$(printf '%s' "$model" | jq -er '.services.traefik.image')
routers=$(printf '%s' "$model" | jq -ec --arg domain "$domain" '
  [.services[].labels] | add as $labels |
  def router:
    "traefik.http.routers.\(.)-rtr." as $prefix |
    {
      rule: ($labels[$prefix + "rule"]
        | gsub("\\$DOMAINNAME"; $domain)
        | gsub("\\$FILESTASH_ARTIFACTS_SHARE_ID"; "reader")
        | gsub("\\$FILESTASH_PUBLISH_SHARE_ID"; "publisher")),
      priority: ($labels[$prefix + "priority"] // "0" | tonumber),
      service: "ping@internal",
      middlewares: ($labels[$prefix + "middlewares"] | split(",")
        | map(select(endswith("@file") or . == "filestash-ls-compress")) + ["upstream"])
    };
  ["office", "filestash", "filestash-mcp", "filestash-ls", "filestash-files", "filestash-html", "filestash-sites", "readeck", "open-webui"] |
  map({key: ., value: router}) | from_entries |
  .legacy = {
    rule: "Host(`legacy.\($domain)`)", service: "ping@internal",
    middlewares: ["chain-tinyauth-relaxed@file", "upstream"]
  }')
docker run --rm --network none -i --entrypoint sh -e ROUTERS="$routers" -e DOMAINNAME="$domain" \
  -v "$PWD/configs/traefik3/rules:/rules:ro" "$image" -eu <<'SH'
export BASE_DOMAINNAME=example.test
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
    filestash-ls-compress:
      headers: {customResponseHeaders: {X-Listing: checked}}
    upstream:
      headers:
        customResponseHeaders:
          Content-Security-Policy: "script-src 'nonce-app'"
          Content-Security-Policy-Report-Only: "default-src 'self'"
EOF
printf '  routers: %s\n' "$ROUTERS" >>routes.yml

trap 'if [ "$?" -ne 0 ]; then printf "%s\n" "${response:-No response from Traefik}" >&2; fi' EXIT

get_headers() {
  target=$1
  shift
  wget -T 2 -S -O /dev/null --header "Host: ${target%%/*}.$DOMAINNAME" \
    "$@" "http://127.0.0.1:8080/${target#*/}" 2>&1
}

# check HOST/PATH CSP-FRAGMENT DEVICES AUTH [WGET-OPTION...]
check() {
  echo "Testing $1"
  target=$1 policy=$2 devices=$3 auth=$4
  shift 4
  response=$(get_headers "$target" "$@")
  test "$(echo "$response" | grep -ic 'Content-Security-Policy:')" = 1
  echo "$response" | grep -i 'Content-Security-Policy:' | grep -Fq "$policy"
  echo "$response" | grep -Fiq "Content-Security-Policy-Report-Only: default-src 'self'"
  echo "$response" | grep -Fiq "Permissions-Policy: camera=($devices), microphone=($devices)"
  case "$target" in
    readeck/*|chat/*|legacy/*)
      echo "$response" | grep -Fiq 'Strict-Transport-Security: max-age=31536000; includeSubDomains; preload'
      echo "$response" | grep -Fiq 'Cross-Origin-Opener-Policy: same-origin-allow-popups'
      ;;
    *)
      echo "$response" | grep -Fiq 'Strict-Transport-Security: max-age=63072000; includeSubDomains; preload'
      test "$(echo "$response" | grep -ic 'Cross-Origin-Opener-Policy:')" = 0
      ;;
  esac
  test "$(echo "$response" | grep -ic 'X-Auth: checked')" = "$auth"
  test "$(echo "$response" | grep -ic 'X-Edge: checked')" = "$edge"
  test "$(echo "$response" | grep -ic 'X-IP: restored')" = "$edge"
}

raw_file() {
  file=$1
  shift
  check "$file" "script-src 'none';" "" 1 "$@"
}

blocked() {
  echo "Testing $1"
  response=$(get_headers "$@") || true
  echo "$response" | grep -Fq '404 Not Found'
}

private_headers() {
  echo "$response" | grep -Fxiq '  Cache-Control: private, no-store'
  echo "$response" | grep -Fxiq '  Referrer-Policy: no-referrer'
}

frame='--header Sec-Fetch-Dest:iframe --header Sec-Fetch-Site:same-origin'
preview='drive/api/files/cat?path=a.html&render=sandbox'

for edge in 0 1; do
  echo "Testing with edge protection $edge"
  if [ "$edge" = 1 ]; then export CROWDSEC_TRAEFIK_BOUNCER_API_KEY=test; fi
  traefik --providers.file.directory=/test --providers.file.watch=false \
    --entrypoints.test.address=127.0.0.1:8080 --ping.manualrouting=true \
    --global.checknewversion=false --global.sendanonymoususage=false --log.level=ERROR &
  pid=$!
  for attempt in $(seq 1 50); do
    get_headers office/ >/dev/null && break
    sleep 0.1
  done
  check office/ "frame-src 'self' https://*.example.test;" "" 1
  check readeck/ "script-src 'nonce-app'" "" 1
  check chat/ "script-src 'nonce-app'" self 0
  check legacy/ "script-src 'nonce-app'" "" 1

  check drive/files/ "form-action 'self' https://office.$DOMAINNAME;" "" 1
  echo "$response" | grep -Fq "frame-src https://drive.$DOMAINNAME/api/files/cat https://drive.$DOMAINNAME/api/wopi/iframe https://office.$DOMAINNAME;"
  echo "$response" | grep -Fq "style-src 'self' 'unsafe-inline' blob:; img-src 'self' data: https: blob:; font-src 'self' data: blob:;"
  check drive/s/share "script-src 'self' 'unsafe-inline' data:;" "" 1
  check 'drive/files/?next=%2F' "script-src 'self' 'unsafe-inline' data:;" "" 1
  check 'drive/api/mcp?state=test' "frame-ancestors 'none';" "" 1
  echo "$response" | grep -Fq "default-src 'none'; style-src 'unsafe-inline';"
  echo "$response" | grep -Fxiq '  Cache-Control: private, no-store'
  echo "$response" | grep -Fxiq '  Referrer-Policy: same-origin'
  check 'drive/api/files/ls?path=%2F&compact=true' "form-action 'self' https://office.$DOMAINNAME;" "" 1
  echo "$response" | grep -Fiq 'X-Listing: checked'
  check drive/api/files/watch "form-action 'self' https://office.$DOMAINNAME;" "" 1
  test "$(echo "$response" | grep -ic 'X-Listing:')" = 0

  check "$preview" "sandbox allow-scripts;" "" 1 $frame
  echo "$response" | grep -Fxq "  Content-Security-Policy: sandbox allow-scripts; default-src 'none'; form-action 'none'; base-uri 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; frame-ancestors 'self';"
  private_headers
  raw_file "$preview"
  raw_file 'drive/api/files/cat?path=a.html' $frame
  raw_file "$preview" --header Sec-Fetch-Dest:document --header Sec-Fetch-Site:same-origin
  raw_file "$preview" --header Sec-Fetch-Dest:iframe --header Sec-Fetch-Site:cross-site
  raw_file "$preview" $frame --post-data=x
  raw_file "$preview&share=s" $frame
  raw_file "$preview&authorization=t" $frame
  raw_file drive/api/wopi/files/id/contents
  raw_file drive/s/share/a.html
  for path in s/reader/a.html s/publisher/a.html public/share/a.html \
    'api/files%2Fcat?path=a.html' 'api/files%2Fls?path=/' s/share%2fa.html public%2Fshare/a.html s/share/..%2Fpublisher/a.html; do
    blocked "drive/$path"
  done

  check sites/report/ "sandbox allow-scripts;" "" 0
  echo "$response" | grep -Fq "script-src 'self' 'unsafe-inline';"
  echo "$response" | grep -Fq "frame-ancestors 'none';"
  private_headers
  blocked 'sites/report/?share=s'
  blocked 'sites/report/?authorization=t'
  blocked sites/report/ --post-data=x

  kill "$pid"
  wait "$pid"
done
SH
