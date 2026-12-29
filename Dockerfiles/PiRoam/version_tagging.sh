#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"
jq -er '.dependencies["@earendil-works/pi-roam"] | select(test("^[0-9]+[.][0-9]+[.][0-9]+$"))' package.json
