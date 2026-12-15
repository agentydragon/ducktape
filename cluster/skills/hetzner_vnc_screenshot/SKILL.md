---
name: hetzner_vnc_screenshot
description: Take and view screenshots of Hetzner Cloud servers via WebSocket VNC console. Use to diagnose issues when text commands fail — boot problems, unresponsive servers, kernel panics, stuck boot screens, graphical output inspection.
---

# Hetzner VNC Screenshot

Capture screenshots of Hetzner Cloud servers via WebSocket VNC console.

## Usage

No installed command: run the binary from a Ducktape checkout. Pass an absolute `--output`; `bazel run` executes in the runfiles tree.

```bash
# By server name (requires HCLOUD_TOKEN env var)
bb run //cluster/skills/hetzner_vnc_screenshot:vnc_screenshot_bin -- my-server-name --output /tmp/screenshot.png

# With explicit credentials (from `hcloud server request-console`)
bb run //cluster/skills/hetzner_vnc_screenshot:vnc_screenshot_bin -- --url '<wss_url>' --password '<password>' --output /tmp/screenshot.png

# API token instead of HCLOUD_TOKEN; -v for debug logging
bb run //cluster/skills/hetzner_vnc_screenshot:vnc_screenshot_bin -- my-server --token <api-token> --output /tmp/screenshot.png -v
```

Then use the Read tool to view the screenshot.
