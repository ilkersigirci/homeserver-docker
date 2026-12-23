# Open WebUI

Read [Customizing](README.md#customizing) before adding a patch. Keep a UI
change in `frontend/` unless it needs a change to the server contract.

| Area | New files | Changes to upstream | Behavior tests |
| --- | --- | --- | --- |
| UI | [Svelte and TypeScript](frontend/src/) | [Frontend patches](frontend/patches/) | [Vitest](frontend/tests/) |
| Server | [Python](backend/src/open_webui/) | [Backend patches](backend/patches/) | [unittest](backend/tests/) |

## Editing

- Mirror upstream paths under each `src/`. The UI maps to upstream `src/`
  and the server maps to upstream `backend/`. Keep new components and
  modules in normal source files. Patch only the upstream integration points.
- Generate focused diffs against the release in the [Dockerfile](Dockerfile)
  in a scratch directory. Use paths like `a/src/lib/…` for the UI and
  `a/open_webui/…` for the server. Each side applies its patches in filename
  order with `patch -p1` and zero fuzz before copying its source files.
- Reuse upstream session handling and UI components. Render the permissions
  returned by the API. Keep access decisions on the server.

## Verification

From the repository root, run the target for the side you changed. Run the
last command to verify the combined image before handoff.

```sh
docker build --target frontend Dockerfiles/OpenWebUI
docker build --target backend Dockerfiles/OpenWebUI
docker build Dockerfiles/OpenWebUI
```

Each target runs its own tests. For browser checks and release changes see
[Updating](README.md#updating).
