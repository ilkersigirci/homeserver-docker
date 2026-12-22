#!/bin/sh
# Upstream gap: the page's style sheet imports its fonts from
# fonts.googleapis.com. Without internet the browser asks for them at every
# opening, and on a network that drops such requests instead of refusing them,
# the page waits for the answer.
#
# Removes the imports. The page then uses the fonts its own styles fall back
# to.
#
# Removal check: a playground release whose style sheets import no fonts. The
# build stops below when they no longer name fonts.googleapis.com; then delete
# this patch.
set -eu

root=$1

files=$(grep -lF "fonts.googleapis.com" "$root"/assets/*.css) || {
    echo "Removal check: the page's style sheets do not name fonts.googleapis.com:" \
        "delete this patch." >&2
    exit 1
}
# shellcheck disable=SC2086 # One path a word: the names have no spaces.
sed -i 's|@import "https://fonts.googleapis.com/[^"]*";||g' $files
if grep -qF "fonts.googleapis.com" "$root"/assets/*.css; then
    echo "The page's style sheets name fonts.googleapis.com in a way this patch does not remove." >&2
    exit 1
fi
