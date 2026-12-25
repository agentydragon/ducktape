# Rugged auto-rotation

Dell Pro Rugged 12 Tablet RA02260. [Host](../../../nixos/hosts/rugged/default.nix)
enables `hardware.sensor.iio`. Inspect the broken session **before**
`monitor-sensor`, manual claims, raw reads or a daemon restart. Extra clients
and reads change sensor power state.

| Symptom                                                        | Evidence                                                 | Next check                                                      |
| -------------------------------------------------------------- | -------------------------------------------------------- | --------------------------------------------------------------- |
| No `ClaimAccelerometer` from GNOME at login                    | [Mutter startup race](mutter.md)                         | Check panel management, rotation lock and inhibit count         |
| Claim times out after resume, sensor properties still readable | [Empty triggered buffers](iio.md)                        | Check each sensor's trigger, queued data and parent power state |
| Rotation works after daemon restart                            | [Driver selection](iio.md#recovery-and-driver-selection) | Distinguish polled fallback from resumed streaming              |

## Capture before intervention

- System bus — `busctl monitor --system net.hadess.SensorProxy`. Match claim
  and release calls to replies, owners and GNOME Shell / `gsd-power` logs.
  A short quiet interval can also mean a client already holds the claim.
- `org.gnome.Mutter.DisplayConfig` — `PanelOrientationManaged`,
  `GetCurrentState` → `eDP-1` transform, `MonitorsChanged` during rotation.
  Check `org.gnome.settings-daemon.peripherals.touchscreen orientation-lock`
  and `SW_TABLET_MODE`.
- `/sys/bus/iio/devices/iio:device*/` — match `name` (`accel_3d`, `als`).
  Record parent `power/runtime_status` and usage, `buffer/{enable,data_available}`,
  `trigger/current_trigger`, `scan_elements/*_en` before probing
  `in_accel_{x,y,z}_raw`. Device numbers change across boots.

[Optional instrumentation](iio.md#capture-the-first-failing-cycle)
produces high log volume. Leave it off outside active captures.

## Verify on the tablet

At [`18077565ed`](https://github.com/agentydragon/ducktape/commit/18077565edbcd3c71b7b70c5b203c13c0be41574),
`nixosConfigurations.rugged.pkgs` selects Mutter 51.1 and
`iio-sensor-proxy` 3.9. Source checked, activation and live behavior unverified.
Test a fresh login, reboot and suspend/resume with and without the external
display. Keep other sensor clients closed. Confirm the built-in panel rotates
and record the active driver.
