#!/bin/sh
set -eu

# Serialize builds before taking the snapshot so an older build cannot replace a newer one.
exec 9</site
flock -x 9

# Git ignores Priv/ for source control. Publication follows draft frontmatter.
# Snapshot regular files only, omitting dotfiles (including nested .gitignore) and symlinks.
mkdir /tmp/notes
(
  cd /vault
  find . ! -name . -name '.*' -prune -o \
    -type f -exec cp --parents --preserve=timestamps -t /tmp/notes -- {} +
)

release=$(mktemp -d /site/release.XXXXXXXX)
switch=$(mktemp -d /site/.switch.XXXXXXXX)
cleanup() {
  rm -rf -- "$switch"
  if [ "$(readlink /site/html || true)" != "${release##*/}" ]; then
    rm -rf -- "$release"
  fi
}
trap cleanup EXIT
npm run --silent quartz -- build --directory /tmp/notes --output "$release"
test -s "$release/index.html"
test -s "$release/static/contentIndex.json"
chmod 755 "$release"
ln -s "${release##*/}" "$switch/html"
mv -Tf "$switch/html" /site/html
find /site -mindepth 1 -maxdepth 1 -type d -name 'release.????????' ! -path "$release" -exec rm -rf -- {} +
