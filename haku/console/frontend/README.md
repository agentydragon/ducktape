# haku/console/frontend — dashboard SPA

React + Mantine + Tailwind SPA, bundled with Vite, one `ts_library` per file, modeled on
`finance/augur/frontend` (dependencies in the root [`package.json`](../../../package.json),
`//:node_modules/*`; no per-package `package.json`). Production
serves the content-hashed bundle from the baked `haku-console-static` nginx image with
route-specific cache headers.

- `main.tsx` → `app.tsx` → `haku_ui_embed.tsx`: persistent shell. The cross-origin iframe stays
  mounted while content switches between Haku UI and Settings, preserving bridge and in-frame
  state.
- `routing.ts` — trusted Settings page at `/_console/settings`; content-hashed files at
  `/_console/chunks/*`. Every other path is mirrored into Haku UI; the last frame path is remembered
  per tab across console-page detours.
- `shell_chrome.tsx` — fixed-width left icon rail: bridge capability-request drawer, page icons,
  and location-sharing, screenshot-capture, and session-expiry indicators with trusted controls.
  The request drawer handles only Agent UI bridge geolocation and screenshot requests.
- `settings_panel.tsx` — Agent access and deployment commit links.
- `open_external.ts` — `openExternal(url)`: new tab, opener severed; used by the `openLink` bridge action.
- `client.ts` — `openapi-fetch` client typed from the backend's OpenAPI schema (`:schema` runs
  `//haku/console:export_schema_bin`; Pydantic models are the wire contract), with config, operator,
  deployment, agent enrollment, and launch-routine helpers.
- `confirm_dialog.tsx` — trusted top-layer confirmations for bridge launches and off-whitelist opens.
- `styles.css` — production Tailwind + `@mantine/core` CSS, imported by `main.tsx`. Vite's Tailwind
  plugin takes class names from the bundle's inputs. `preview_styles.css` adds the renderer-only
  styles for the per-server preview targets.
- `tool_call_card.tsx` + `tool_rendering/` — development preview for historical calls. The sole
  custom widget displays `haku_routine.launch_routine` instructions, validated by the
  [historical request schema](tool_rendering/index.tsx). Other arguments and completed results use
  generic JSON views. The production `:bundle` excludes this subtree and its stylesheet inputs.
- `icons.tsx` — shell icon defaults and renderer exports. Use
  [individual Tabler imports](../../../util/frontend/README.md#tabler-icons).
- `periodic_refresh.ts` — shared 30 s polling interval for Settings resources.
- `index.html` — the page Vite starts from; `vite_bundle(hash_entry = True)` rewrites its script and
  logo to `/_console/chunks/` and adds the stylesheet.

```bash
bbr build //haku/console/frontend/...      # compile + type-check
bbr build //haku/console/frontend:bundle   # production bundle (dist/)
bbr test //haku/console/frontend/...       # vitest, previews, screenshots
```
