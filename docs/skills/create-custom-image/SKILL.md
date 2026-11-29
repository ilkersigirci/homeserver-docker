---
name: create-custom-image
description: Create or update repository custom Docker images under Dockerfiles with matching per-image GitHub Actions workflows, GHCR naming, Renovate flow, version tagging, and validation. Use when adding a new custom image, changing an existing custom image build context, wiring custom image publishing, or updating custom image workflow conventions in this repository.
---

# Create Custom Image

Read [Custom Images](../../RUNNING.md#custom-images), the shared
`.github/workflows/custom-images-build.yml`, and one wrapper such as
`.github/workflows/custom-images-gatus.yml`. Work from the repository root.

## Steps

1. Add `Dockerfiles/<Name>/Dockerfile` and pin every `FROM` image to a digest.
    Provide the tag the shared workflow publishes: `ARG IMAGE_VERSION=<tag>`
    used in the upstream `FROM` line, or an executable `version_tagging.sh`
    that prints one tag. Keep `version_tagging.sh` out of the build context with
    `.dockerignore`.
2. Copy an existing wrapper to `.github/workflows/custom-images-<slug>.yml`.
    Change only its display name, its `Dockerfiles/<Name>/**` paths, and the
    `name`, `context` and `repository` inputs. Keep version resolution and the
    builder call in the shared workflow.
3. If the image needs Renovate rules, place them as described in
    [Renovate Package Rule Placement](../../RUNNING.md#renovate-package-rule-placement).
4. Switch Compose to the published image with
    [Public Package Bootstrap](../../RUNNING.md#public-package-bootstrap).

## Validation

- Run `uvx prek run --files <changed-files>`.
- Run `uvx --from actionlint-py actionlint <changed-workflow-files>` when workflows changed.
- Run `just renovate-validate` when `renovate.json` changed.
- Run `version_tagging.sh` when added or changed and confirm stdout is one valid Docker tag.
