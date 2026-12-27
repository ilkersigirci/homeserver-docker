# Open WebUI

Read [Customizing](README.md#customizing) before adding a patch. Keep a UI
change in `frontend/` unless it needs a change to the server contract.

| Area | New files | Changes to upstream | Behavior tests |
| --- | --- | --- | --- |
| UI | [Svelte and TypeScript](frontend/src/) | [Frontend patches](frontend/patches/) | [Vitest](frontend/tests/) |
| Server | [Python](backend/src/open_webui/) | [Backend patches](backend/patches/) | [unittest](backend/tests/) |

## Adding a feature

- Mirror upstream paths under each `src/`. The UI maps to upstream `src/`
  and the server maps to upstream `backend/`. Keep new components and
  modules in normal source files. Patch only the upstream integration points.
- Follow [VectorStores](frontend/src/lib/components/workspace/VectorStores.svelte)
  for a workspace feature. Keep private children in a sibling directory
  named after the parent. Put API calls in [apis](frontend/src/lib/apis/).
  For a server feature, keep HTTP handlers in [routers](backend/src/open_webui/routers/)
  and share client code in [utils](backend/src/open_webui/utils/).
- Use upstream’s reactive `$i18n.t` with complete phrases and named parameters.
  Reuse bundled keys first. Put missing keys in the [locale dictionaries](frontend/locales/).
  The build fills gaps, rejects overwrites and runs Open WebUI’s placeholder check.
- Generate focused diffs against the release in the [Dockerfile](Dockerfile)
  in a scratch directory. Use paths like `a/src/lib/…` for the UI and
  `a/open_webui/…` for the server. Each side applies its patches in filename
  order with `patch -p1` and zero fuzz before copying its source files.
- Reuse upstream session handling and UI components. Render the permissions
  returned by the API. Keep access decisions on the server.

## Verification

Test the behavior a user or API caller depends on. Reuse the [WebUI test
context](frontend/tests/i18n.ts) for translated components. Exercise the real
router with a [mock gateway](backend/tests/test_vector_stores.py) when testing
HTTP behavior. Both test directories are discovered automatically.

From the repository root, run the target for the side you changed. Run the
last command to verify the combined image before handoff.

```sh
docker build --target frontend Dockerfiles/OpenWebUI
docker build --target backend Dockerfiles/OpenWebUI
docker build Dockerfiles/OpenWebUI
```

Each target runs its own tests. For browser checks and release changes see
[Updating](README.md#updating).
