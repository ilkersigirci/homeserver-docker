---
name: publish-artifact
description: Publish or update a private static report, diagram, or interactive site in the homelab gallery when the user requests publication. Keep previews local.
---

# Publish an artifact

Everyone on the allowed private networks can read published files.
Review the output for credentials and sensitive exports. Exclude source
trees, dependencies, hidden files and symbolic links. Stop if the user
has not asked to publish.

Prepare an `index.html` with a descriptive title. Prefer a self-contained
page. Use relative asset paths and bundle scripts locally as classic
scripts. The sandbox blocks module loading across origins, network
fetches, storage, forms and framing. Test desktop and mobile interactions.

1. Use `ls` on `/jet/media/sites/`. Choose a short lowercase slug with
    hyphens between words. For a new site, use `mkdir` for its directory.
    If the slug exists, update only when the user requested that update.
2. Use `mkdir` for subdirectories and `save` for static assets. Send binary
    content as standard base64 with `base64` set to true. Leave `overwrite`
    off except for specific files the user asked to replace.
3. Save `/jet/media/sites/<slug>/index.html` last. Leave the gallery root
    alone. Filestash builds the gallery from published directories.
4. Verify the files with `cat` or `ls`. Open
    `https://sites.nas.ilkerflix.com/<slug>/` and check the main interaction
    under the site policy. Check the gallery link and give the user the
    directory URL. If browser access is unavailable, say what remains
    unverified. Check the destination before retrying a failed upload.
