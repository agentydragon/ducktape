# GNOME

The [Dashboard extension](../dashboard/gnome/) adds separate AI Quotas and Spending buttons to the top bar.
Its preferences window has a page for each button, including an independent visibility switch.
Existing `org.gnome.shell.extensions.aiquota` and `org.gnome.shell.extensions.plaid-spend` settings
paths are preserved. Both indicators use the Dashboard daemon on the session bus, with separate
views and sync status. Either menu can start Authentik sign-in for the desktop.

## Distribution ZIP

```bash
bazelisk build //dashboard/gnome:dashboard_zip
# bazel-bin/dashboard/gnome/dashboard.zip
```

Home Manager, the devkit and render tests consume this ZIP. The extension files live at the archive
root. [Metadata](../dashboard/gnome/metadata.json) owns the UUID and supported Shell versions.
The [Nix artifact checks](../nix/flake/artifact-checks.nix) compare the pinned ZIP's metadata with the
checkout UUID and the Shell version in nixpkgs. Render tests use the Shell in the [test image](test_image/),
which can differ from the desktop release.

## Nested devkit shell

```bash
bazelisk run //dashboard/gnome:devkit
bazelisk run //dashboard/gnome:devkit -- --quota-fixture /path/to/quota-view.json --spend-fixture /path/to/spend-fixture.json
bazelisk run //dashboard/gnome:devkit -- --live
bazelisk run //dashboard/gnome:devkit -- --host-daemon
```

The launcher requires `gnome-shell`, `unzip`, `jq` and `glib-compile-schemas`. It uses an isolated
settings database, cache and session bus. It detects a hand-installed copy of the same UUID in
`~/.local/share/gnome-shell/extensions/` that would shadow the checkout. Close the nested window
to stop the shell and its checkout daemon.

By default, Spending shows a synthetic allowance and pace history. Supply another
[spend fixture](../dashboard/gnome/spend/fixtures/) or a [quota fixture](../dashboard/aiquota/testing/fixtures/)
converted to the API view JSON with `dashboard.aiquota.testing.quota_fixtures.load_quota_view_fixture`.

- `--live` starts the checkout daemon with in-memory credentials. Sign in from either menu.
  The loopback callback port is shared with the installed daemon, so run one login attempt at a time.
  Use `DASHBOARD_API_URL`, `DASHBOARD_OIDC_ISSUER` and `DASHBOARD_OIDC_CLIENT_ID` to override defaults.
- `--host-daemon` connects both indicators to the running host daemon. Sign-in from the preview
  also operates on the host daemon.

## Running session

```bash
gnome-extensions enable dashboard@allegedly.works
gnome-extensions prefs dashboard@allegedly.works
journalctl --user -f
```

## Render tests

`//dashboard/gnome/quota:test_render` and `//dashboard/gnome/spend:test_render` exercise the shared ZIP
in GNOME Shell. Their fixture screenshots support visual review, and the tests check render health
and selected behavior.

### Layout debugging

```bash
bbr test //dashboard/gnome/quota:test_render --test_env=GNOME_LAYOUT_DEBUG=1 --test_filter=<test>
```

`GnomeMenuCapture.capture` publishes `layout-tree` and `layout-overlay` alongside the screenshot.
The tree records actor types, style classes, text, screen boxes, and minimum and natural widths.
The overlay outlines actors and labels meters with allocated and requested width. Fetch the artifacts
with `bbapi artifact list <invocation>` and `bbapi artifact download <invocation> files/<hash>`.
A parent's available width and its children's `x_expand` settings determine allocations.
