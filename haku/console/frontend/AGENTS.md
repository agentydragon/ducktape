@README.md

## Visual changes: render and inspect before hand-off

```bash
bbr test //haku/console/frontend:screenshots
```

- `:screenshots` captures the production shell, bridge capability-request drawer, Settings, not-found,
  and session-expiry surfaces in light and dark themes. Browser rendering runs on RBE. Review the
  captured images, not only the pass result.
- A new shell surface needs a matching scene in `harness/harness.tsx` and capture in `test_visual.py`.
- A single-component scene renders inside its real production container (request cards:
  `.haku-shell-panels`) and screenshots that element — no hardcoded width or full-viewport shot
  (<../../../testing/frontend_visual/README.md>).
