# Missing Mutter accelerometer claim

2026-04-25, GNOME Wayland on `seat0`, session 2. [Triage](README.md).
Mutter 49.2 had a negative inhibit count before the first orientation event.

## Broken session

`gcore` of `gnome-shell` with matching Shell and Mutter debug outputs.
Follow `MetaContextPrivate.backend` → `MetaBackendPrivate`.

| Object                      | Fields                                                                                                                                      |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `orientation_manager`       | `has_accel=1`, `orientation_locked=0`, `should_claim=0`, `is_claimed=0`, `orientation=META_ORIENTATION_UNDEFINED`, **`inhibited_count=-1`** |
| `monitor_manager` (private) | `initial_orient_change_done=0`, `power_save_mode=META_POWER_SAVE_ON`, `power_save_inhibit_orientation_tracking=0`                           |

`src/backends/meta-orientation-manager.c` at `e14c662` —
`sync_accelerometer_claimed()` requires `self->iio_proxy && self->inhibited_count == 0`
(lines 287–326). `meta_orientation_manager_uninhibit_tracking()` decrements
unconditionally (527–532). The dump explains the missing claim. Callback
order inferred from source, never traced at login.

1. `iio_proxy_ready()` → `update_has_accel()` emits
   `notify::has-accelerometer` before synchronizing the claim.
2. With touch mode, built-in panel and accelerometer present,
   `meta-monitor-manager.c` → `update_panel_orientation_managed()`
   (1096–1131) marks orientation managed and releases an inhibit.
3. The first `orientation-changed` handler hasn't acquired it yet.
   Count 0 → −1. Back in `iio_proxy_ready()`, the claim stays suppressed.
   In the working order the count goes 0 → 1 → 0.

## Controls

- `Intel HID switches` (`INTC107B:00/input/input13`, `event9`, `SW=2`)
  reported `0x2 [1]` (tablet). Rotation unlocked. `HasAccelerometer` and
  `HasAmbientLight` true. Raw acceleration changed. A manual claim worked.
  `monitor-sensor` went from undefined to `normal`, `left-up`, `right-up`.
- `PanelOrientationManaged` and `HasExternalMonitor` true, DRM panel
  orientation normal. Physical rotation left `eDP-1` at transform 0, no
  `MonitorsChanged`. Temporary `ApplyMonitorsConfig` verified and applied
  0 → 1 (90°) → 0 with both monitors connected. See also
  `src/tests/monitor-orientation-tests.c` (lid open).
- Lock toggle reached Shell in `strace`. No `ClaimAccelerometer`,
  `ReleaseAccelerometer` or orientation traffic. Disconnecting `DP-1`,
  restarting the proxy and disabling `display-scale-switcher` then all user
  extensions didn't help. A `gsd-power` light-sensor release denial and
  polkit re-registration at login don't explain the negative count.
- Generations `system-{78,95,96}` shared `gnome-settings-daemon` 49.1 and
  `/nix/store/n6qcqizvig95j7839fh1s3qm71wgvjsx-mutter-49.2`.
  No package change isolates the reported regression.

## Fix

Mutter `dc7eca63c` added the inhibit API. `9bed859ad` (!4119) tied it to
panel management. [!4962](https://gitlab.gnome.org/GNOME/mutter/-/merge_requests/4962)
tracks ownership. In 51.1, `sync_orientation_unmanaged_inhibit()` compares
`!manager->panel_orientation_managed && priv->initial_orient_change_done`
with `priv->orientation_unmanaged_inhibited` before changing the count.

One fresh sign-in worked with the local 49.2 patch.
[#17160](https://github.com/agentydragon/ducktape/pull/17160) removed it and
its defensive counter guard with Mutter 50.6. For claims that **time out**
on patched builds, see [the separate May failure](iio.md).
