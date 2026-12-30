---
name: publish-artifact
description: Publish or update a private static report, diagram, or interactive website in the homelab artifact library when the user requests publishing. For a local preview alone, keep the work local.
---

# Publish an artifact

Prepare a clean output directory with a descriptive HTML title and an
`index.html`. Use relative asset paths. Inline data and bundle browser
dependencies locally with classic scripts. The site sandbox blocks module
loading across origins, network fetches, storage, forms and framing.

Check the output for credentials, sensitive exports, hidden files and
symbolic links. Everyone on the allowed private networks can read it.
Exercise the main interaction on desktop and mobile.

When the user has requested publication, run
`publish-artifact <slug> <output-directory>` on the NAS. The
[script](scripts/publish-artifact) also runs directly with Python 3.
Choose a short lowercase hyphenated slug. Use `--update` only when
replacing the requested artifact. It replaces matching files and keeps
other assets. Use `--reindex` alone to rebuild the gallery after manual
folder changes.

The command verifies uploads over HTTPS. Test the printed directory URL
in a browser with the real site policy, then give the user that link.
If any upload fails, check the destination before retrying. Never include
publisher credentials or internal share links in a report or chat.
