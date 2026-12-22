#!/bin/sh
# Upstream gap: the page fetches its code editor, Monaco, from cdn.jsdelivr.net
# when it opens. Without internet the editor stays at "Loading...", and the
# schema, the relationships and the assertions are all written in it.
#
# Points the page at /monaco/vs, where the Dockerfile puts the same Monaco
# release.
#
# Removal check: a playground release whose page carries its editor. The build
# stops below when the page no longer names the CDN; then delete this patch and
# the Dockerfile's monaco stage, MONACO_VERSION and COPY.
set -eu

root=$1
cdn="https://cdn.jsdelivr.net/npm/monaco-editor@${MONACO_VERSION}/min/vs"

files=$(grep -lF "$cdn" "$root"/assets/*.js) || {
    echo "Removal check: the page does not name $cdn. Either it asks for another" \
        "Monaco release: set MONACO_VERSION and the checksum in the Dockerfile to" \
        "that one. Or it no longer fetches the editor: delete this patch." >&2
    exit 1
}
# shellcheck disable=SC2086 # One path a word: the names have no spaces.
sed -i "s|$cdn|/monaco/vs|g" $files

# The page may name Monaco on the CDN in another form, which would still be
# asked for.
if grep -lF "cdn.jsdelivr.net/npm/monaco-editor" "$root"/assets/*.js; then
    echo "The files above still name Monaco on the CDN: make this patch cover it." >&2
    exit 1
fi
