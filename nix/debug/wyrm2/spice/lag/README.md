# SPICE typing latency

2026-01-27, `wyrm` (VM 100). GNOME/Xorg burst mean fell from 462 to 152 ms
with SPICE video encoding off **and a slower burst**. VirGL at the slower
rate gave 157 ms. For Wyrm2 (VM 110) see [display and audio](../README.md).

## Six recordings

Atlas (Wayland) ran native `remote-viewer` → `[::1]:3128` → local QEMU
(`ss -tnp`). Guest Neovim on a bare VT or in a GNOME terminal. QXL used
[llvmpipe](glxinfo-excerpt.txt) for compositing. `vga: virtio-gl` used the
host AMD iGPU. Both passed-through 5090s were idle apart from 4 MiB each
for Xorg (driver 580.82.09, CUDA 13.0).

All times in ms. `all` / `off` = Proxmox `videostreaming` (`off` had no
`spice_enhancements` line). Local recording IDs under ignored `results/`.

| Recording                                    | Guest | VGA       | Video | Spacing |  Used | Raw mean [bounds] | Min–max | Adjusted mean | Frame / fps |
| -------------------------------------------- | ----- | --------- | ----- | ------: | ----: | ----------------- | ------- | ------------: | ----------- |
| `2026-01-27T04:19_baseline`                  | VT    | QXL       | all   |    3000 | 10/10 | 98 [91–106]       | 87–128  |           ~58 | 30.2 / 33.2 |
| `2026-01-27T04:41_gnome`                     | GNOME | QXL       | all   |    3000 | 10/10 | 147 [143–152]     | 120–159 |          ~107 | 29.7 / 33.6 |
| `2026-01-27T04:51_gnome_burst`               | GNOME | QXL       | all   |     200 | 40/40 | 462 [458–465]     | −74–764 |          ~422 | 25.3 / 39.6 |
| `2026-01-27T06:17_vt_burst_clean`            | VT    | QXL       | all   |    ~200 | 37/40 | ~93 [80–103]      | 80–103  |           ~53 | 27.9 / 35.8 |
| `2026-01-27T16:23_gnome_novideostream_burst` | GNOME | QXL       | off   |    ~280 | 40/40 | 152 [159–146]     | 34–578  |          ~112 | 26.2 / 38.2 |
| `spice_latency_9qbkb_c8`                     | GNOME | virtio-gl | off   |    ~280 | 40/40 | 157 [141–174]     | 68–553  |          ~117 | 27.9 / 35.8 |

- GNOME, `all` — first five keys ~160 ms, then 500–750 ms. Multiple keys
  appeared together as the backlog cleared. −74 ms is a measurement artifact.
  VT stayed flat (three clock misreads excluded).
- Both `off` runs stayed flat apart from suspected clock misreads. QXL
  bounds are inverted as recorded. VirGL marker `X` spanned 138–968 ms
  (midpoint 553). Other VirGL samples ranged from 68 to 177 ms.
- Encoding frequently changing regions on top of software compositing
  could explain the backlog. A repeat would need matched send intervals
  and a non-compositing desktop control to isolate video and Mutter costs.
  Playback and `videostreaming=filter` were untested.
- 2026-04-16, GNOME 49 Wayland on plain virtio at 3840×2081 felt
  responsive. No timed comparison. The January slowdown occurred on Xorg.

## Measurement

[Recorder](record.py) on Atlas needs GNOME Shell screencast, PyGObject,
`ydotoold`, `ydotool` and FFmpeg. [Analyzer](analyze.py) uses NumPy, Pillow
and the OpenAI client ([environment](.envrc)).

1. Guest — `nvim --clean -c "set guicursor=a:blinkon0" -c "startinsert"`.
   Keep the status column and Atlas terminal clock visible together.
2. Atlas, this directory — start one capture per fresh buffer and output
   directory. Focus SPICE within five seconds. The recorder injects shuffled
   characters into the focused window.

   ```bash
   python record.py --samples 40 --delay 0.2 --output-dir "${scratch:?}/burst"
   python analyze.py "$scratch/burst"
   ```

   Steady run — `--samples 10 --delay 3`. Delay starts **after** each
   `ydotool` call. Check spacing in `metadata.json` → `sent_timestamps`.

3. Analyzer extracts `frames/` from `recording.webm` if needed. Default
   local pixel diff times the next large change from **after** injection.
   The table used `--vision`, which sends uncached screen frames to OpenAI
   (`gpt-4o`, `OPENAI_API_KEY`). Only use with shareable captures.
   Cache `~/.cache/spice-latency/vision/` keys on prompt and image.

Vision timing starts **before** injection. First frame with `vim_col - 1`
at least the marker count (text length fallback) and preceding frame bound
its appearance. Missing previous clock → subtract one mean frame interval.
Raw means average midpoints, brackets average the two bounds separately.
Adjusted means subtract an estimated 40 ms (20 ms hold + 20 ms inter-key).

## Background

- [SPICE settings](https://pve.proxmox.com/wiki/SPICE), [video lag report](https://bugzilla.redhat.com/show_bug.cgi?id=1020393),
  [QXL](https://github.com/virt-manager/virt-manager/issues/752), [llvmpipe](https://www.phoronix.com/forums/forum/linux-graphics-x-org-drivers/opengl-vulkan-mesa-gallium3d/998510-even-with-an-intel-core-i9-7980xe-llvmpipe-is-still-slow).
- Earlier Wayland reports from [Proxmox](https://forum.proxmox.com/threads/spice-performance-sluggish.85333/),
  [Arch guests](https://forum.proxmox.com/threads/arch-linux-vm-spice-sluggish-performance.103092/)
  and [Manjaro](https://forum.manjaro.org/t/manjaro-gnome-vm-spice-wayland-performance-issues/99133).
- [Venus](https://docs.mesa3d.org/drivers/venus.html) and [Proxmox patches](https://lore.proxmox.com/pve-devel/5595ba2c-b804-4b2c-bc5e-18c6141a9555@proxmox.com/T/)
  for Vulkan. [Looking Glass B7](https://looking-glass.io/docs/B7/faq/)
  lacked production Linux guest support. [Sunshine](https://github.com/LizardByte/Sunshine)
  / [Moonlight](https://moonlight-stream.org/) on [Proxmox](https://forum.proxmox.com/threads/trying-proxmox-with-sunshine.125200/)
  later ran with [software encoding](../../remote_desktop/README.md#restore-a-remote-session).
