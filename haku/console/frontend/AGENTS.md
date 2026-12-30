@README.md

## Visual changes: render and inspect before hand-off

```bash
bbr test //haku/console/frontend/visual:visual_console_test
```

- [`console.test.ts`](visual/console.test.ts) captures the production shell, bridge capability-request drawer, Settings, not-found,
  and session-expiry surfaces in light and dark themes. Browser rendering runs on RBE. Review the
  captured images, not only the pass result.
- A new shell surface needs a mount function in [`console.fixture.tsx`](visual/console.fixture.tsx) and a
  case in the spec.
- A single-component scene renders inside its real production container (request cards:
  `.haku-shell-panels`) and screenshots that element — no hardcoded width or full-viewport shot
  (<../../../testing/frontend_visual/README.md>).
