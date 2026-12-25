# Claims timed out after resume

2026-05-08, portrait stuck. [Triage](README.md). Triggered buffers stopped
delivering data while polled reads worked. The first failing suspend cycle
was never captured. Kernel vs firmware cause remains open.

## Broken session

- `PM: suspend exit` → `Failed to claim accelerometer: Timeout was reached`
  and `Claiming light sensor failed: Timeout was reached` (May 7 18:05 and
  23:39, May 8 14:11 and 19:56). Patched Mutter 49.4,
  `Ignoring unmatched orientation tracking uninhibit` present in
  `libmutter-17.so` but absent from the journal.
- `HasAccelerometer=true`, `AccelerometerOrientation="normal"` returned
  promptly before tracing. With `strace`, a six-second claim attempt showed
  only `NameOwnerChanged` on client disconnect. Receipt of that method call
  by the daemon remains unconfirmed.
- `iio-sensor-proxy` PID 1185 since May 5 22:24. Four threads in
  `ppoll`/`futex`, no IIO fd among nine inspected. Every ~700 ms,
  `openat(O_RDONLY|O_NONBLOCK)` → `read` → `EAGAIN` → `close` on both
  `/dev/iio:device{3,4}`. No HID sensor or IIO errors around resume.
- All seven triggers present. Ambient light (ALS) and acceleration each
  had `buffer/enable=1`, 10 Hz, triggers `als-dev3` and `accel_3d-dev4`.
  Live raw acceleration `(333425, 5023, -928740)`. No 500 ms discovery
  warnings at boot. An armed buffer alone doesn't establish delivery.

## Recovery and driver selection

**After capture**, stop the proxy and let the parent suspend. This
interrupts all sensor clients. The May trial used 30 s for a 3 s autosuspend
delay. Recheck both sensors independently.

```bash
systemctl stop iio-sensor-proxy.service
sleep 30
systemctl start iio-sensor-proxy.service
```

- First restart — stopping already cleared both buffer enables before the
  redundant sysfs writes. Both buffers then failed discovery
  (`did not have data within 0.5s`). Claims worked, orientation changed
  `normal` → `left-up`, light readings 145.127, 145.845, 146.680 lux.
  No login required. During a new claim the trigger stayed empty, scan
  elements and buffer disabled, no IIO fd. **Polled fallback** restored
  rotation without demonstrating buffered recovery.
- Instrumented starts — 20:54 polled acceleration, buffered ALS. 21:19
  after the 30 s pause, `Found IIO buffer accelerometer`, polled ALS.
  Two starts establish different outcomes per sensor. Alternation on
  every restart remains unproved.
- May 19 — user confirmed rotation after several boots and resumes.
  `iio:device5` had `buffer/enable=1`, `accel_3d-dev5` and
  `Accel read from IIO` logs. Local Mutter patch still active.

## How a missing sample delays a claim

`iio-sensor-proxy` 3.8 incident, key paths also present in 3.9 under `src/`.

1. `drv-iio-buffer-accel.c` → `iio_buffer_accel_discover()`.
   `iio-buffer-utils.c` → `buffer_drv_data_new()` sets frequency, scan
   elements, trigger and ring buffer (length 128). `is_buffer_usable()`
   waits 500 ms for `POLLIN`. Failure rejects the driver for that sensor.
   `buffer_drv_data_free()` clears the buffer, trigger and scan enables.
2. `iio-sensor-proxy.c` → `handle_generic_method_call()` queues the first
   claim and any arrivals during startup in
   `sensor_startup_dbus_invocations_delayed[type]`. `accel_changed_func()`
   or `light_changed_func()` → `maybe_notify_sensor_startup_finished()`
   completes them. Device removal can fail pending calls.
3. Both accelerometer drivers read immediately and every 700 ms.
   Buffered `read_orientation()` → `prepare_output()` returns on
   `EAGAIN` without notifying. No first-sample timeout or rediscovery
   on persistent `EAGAIN` in the observed path. This explains how calls
   **could** hang. No delayed queue dump from the incident.
   `drv-iio-poll-accel.c` → `poll_orientation()` reads sysfs directly.

## Runtime power measurements

May 8 after enabling instrumentation. Parent runtime power state and usage
count, then manual buffer enables under dynamic debug (`hid_sensor_trigger`,
`+pmf`). Device IDs identify this boot only.

| Test phase                                  | accel parent       | als parent         |
| ------------------------------------------- | ------------------ | ------------------ |
| Wedged (mutter holding accel polled)        | active, usage=0    | suspended, usage=0 |
| 30s after `systemctl stop`                  | suspended, usage=0 | suspended, usage=0 |
| After restart (buffered accel + polled als) | active, usage=1    | suspended, usage=0 |

| Test                                                      | `_hid_sensor_power_state` | `hid_sensor_push_data` | data_available | parent runtime_status |
| --------------------------------------------------------- | ------------------------- | ---------------------- | -------------- | --------------------- |
| Manual arm accel (parent=active)                          | 0                         | 0                      | 0              | active                |
| Manual arm als (parent=suspended)                         | 1                         | 0 (different module)   | 6              | suspended             |
| Manual arm accel after 30s daemon stop (parent=suspended) | 1                         | 1                      | 1              | active during enable  |

ALS (`HID-SENSOR-200041`) logged D0/report-all (2/2) and disable/no-events
(6/1). Acceleration
(`HID-SENSOR-200073`) logged neither during the failed arm.

```text
hid_sensor_trigger:_hid_sensor_power_state: HID_SENSOR HID-SENSOR-200041 set power_state 2 report_state 2
hid_sensor_trigger:_hid_sensor_power_state: HID_SENSOR HID-SENSOR-200041 set power_state 6 report_state 1
```

Working hypothesis — Mutter's continuous claim in tablet mode keeps
polled acceleration reads 700 ms apart. Each raw read can reset the 3000 ms
autosuspend timer (`pm_runtime_get_sync` → `pm_runtime_put_autosuspend`).
An already active parent skips runtime resume and its HID feature write.
A long pause allowed the accelerometer to resume and deliver data. That
explains persistence better than onset. The table shows both parents
suspended after the stop, so parent state alone doesn't predict ALS discovery.

## Capture the first failing cycle

[Instrumentation](../../../nixos/hosts/rugged/iio-debug.nix) —
`ducktape.iioDebug.enable` defaults off on Rugged. **High volume** —
13,211 journal lines in ten minutes. [Disable after capture and clear runtime
debug flags](../stalls/README.md#symptom-and-earlier-suspects-2026-05-19-to-2026-06-11).

- `/var/log/iio-bracket/` — pre/post sleep snapshots, log tails, sensor
  properties, IIO state and daemon stacks/fds. Collect parent state, claim
  owners and a kernel log cursor separately. Snapshot raw reads may wake
  devices. Correlate with `G_MESSAGES_DEBUG=all` and kernel `+pmf` logs.
- `/var/log/iio-watchdog.log` — 60 s journal counts. `WEDGE` requires
  `n_ok=0` and `n_eagain>30`, triggers `/var/log/iio-wedge/<timestamp>/`.
  No automatic recovery or test claim. `mode` samples the current trigger
  while counts cover a time window. Both drivers log `Accel read from IIO`.
  `No new data available` can include ALS or compass. Check device names
  and discovery logs before inferring driver or health.
- Compare working vs first failing s2idle cycle. Vary a held claim vs no
  clients, check ALS and acceleration separately, then `gyro_3d`, `magn_3d`,
  `dev_rotation`, `incli_3d`, `relative_orientation`. A controlled
  `rtcwake -s 60 -m mem` trial or an active claim/wait/release loop changes
  the workload. Keep separate from passive observation.
- If the call reaches the daemon, trace `read_orientation`, `prepare_output`,
  `accel_changed_func` and `maybe_notify_sensor_startup_finished`.
  Inspect `data->clients[i]`, delayed invocation count, scan size and
  `client_release` / `client_vanished_cb`. In GDB check
  `data->sensor_startup_dbus_invocations_delayed[i]->len` and
  `drv_data->buffer_data->scan_size`. Compare buffer
  `data_available` against reads to separate missing pushes from unread data.

- Before considering forced polling, compare power use and ALS behavior
  under `gsd-power`. The two acceleration paths share a timer interval.
  Restarting on every resume interrupts rotation and hides the failure.

### Kernel and firmware leads

Unresolved — lost streaming state across s2idle, stale runtime power
accounting, or a claim racing resume. Capture before toggling buffer enable
alone or reloading modules. Reload recovery narrows where state lives.
Failure still leaves firmware and persistent IIO core state in scope.

- `drivers/iio/common/hid-sensors/hid-sensor-trigger.c` —
  trace `hid_sensor_data_rdy_trigger_set_state` (requested state, return
  code, caller), `_hid_sensor_power_state`, `hid_sensor_runtime_{suspend,resume}`
  against `drivers/base/power/runtime.c`, `kernel/power/suspend.c`.
- `drivers/iio/{accel/hid-sensor-accel-3d,light/hid-sensor-als}.c` —
  `accel_3d_{proc_event,capture_sample}` → `iio_push_to_buffers*` →
  `iio_trigger_notify_done`. Compare `industrialio-{trigger,buffer}.c`,
  `buffer/{industrialio-triggered-buffer,kfifo_buf}.c` and
  `iio_buffer_chrdev_read` with available `power:*`, `hid:*`, `iio:*` events.
- `drivers/hid/hid-sensor-hub.c` — `sensor_hub_{get,set}_feature`,
  raw reports and `drivers/hid/intel-ish-hid/` transport. Preserve firmware
  version/reset state and available `/sys/kernel/debug/{iio,intel_ishtp}`,
  `/sys/class/mei/mei0` counters. Compare kernels or firmware only with a
  reproducible trigger.
