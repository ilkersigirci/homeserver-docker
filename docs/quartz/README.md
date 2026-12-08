# Publish SilverBullet notes

Run `just quartz-publish` on the NAS for the first export and whenever you want
to refresh the site. The [Quartz builder](../../apps/quartz.yml) runs once and
downloads the theme and fonts at build time. Nginx serves the static export
through Traefik. Restarting the stack serves the last export. After publishing,
reload an already-open tab to refresh its note and search index.

Quartz publishes saved Markdown, including notes under `Priv/`. Mark a page
`draft: true` in YAML frontmatter to withhold it. The
[site settings](../../configs/quartz/quartz.config.yaml) exclude SilverBullet's
top-level library and limit attachments to those referenced by published pages.
Links and prose in a published note are visible to readers.

The [publish script](../../scripts/quartz/publish.sh) takes a regular-file copy
so Git ignore rules cannot hide notes from Quartz. It switches the site to the
completed export in one rename. A failed build leaves the previous export live.

SilverBullet's Baseline Dark is a port of the Obsidian Baseline theme. Quartz
loads Baseline through its theme plugin. The [stylesheet](../../configs/quartz/custom.scss)
adapts the toolbar and page card to the SilverBullet layout.

For a SilverBullet query or widget, save a baked section or review a clean
Markdown export before publishing its result. Quartz renders the saved Markdown.
