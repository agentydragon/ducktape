# SPICE audio dropouts on Wyrm2

2026-04-16–17, VM 110 (q35). GNOME 49 Wayland, `vga: virtio,memory=256`,
two RTX 5090s via VFIO. PipeWire 1.4.9, `pipewire-pulse`, WirePlumber.
SPICE `ich9-intel-hda` on card 1. Card 0 had no codecs.

## Browser playback at 48 kHz

[Quantum sweep](pw-quantum-test.sh) — 30 s per setting. ALSA sink
`pw-top` → cumulative `ERR` deltas. Local capture `results/20260416T132850/`.

**Gotcha** — the script changes live PipeWire settings and exits with
`clock.force-quantum=0`, `clock.min-quantum=1024`. No cleanup on interruption.
Record and restore both settings. [Wyrm2 NixOS](../../../../nixos/hosts/wyrm2/default.nix)
sets default and minimum to 2048. Chrome's `node.latency=1024/48000`
could pull the quantum down to 1024 with a lower minimum.

| Quantum | Latency | Xruns/30s |
| ------- | ------- | --------- |
| 256     | ~5.3ms  | ~2427     |
| 512     | ~10.7ms | 8         |
| 1024    | ~21.3ms | 3         |
| 2048    | ~42.7ms | 0         |
| 4096    | ~85.3ms | 0         |

The sweep notes report healthy GPUs and no llvmpipe. The
[GPU incident](../../../../../debug/atlas/gpu_lockup_20260417/README.md)
dates both resets to ~13:04 PDT on April 16. The capture name lacks a
timezone. GPU state during the sweep remains unverified.

## Dropouts at 2048

With `GPU_IN_FULLCHIP_RESET` (`nvidia-smi` → `ERR`), even 2048 gave ~0.4
xruns/s (1024 → ~3/s). CPU contention fits the observations.

- Plain virtio lacked VirGL. Mutter logged `falling back to kms_swrast`.
  GNOME Shell used ~380% CPU with 16 `llvmpipe-*` threads. With healthy
  GPUs it used ~197 MiB on GPU 0 and normal CPU.
- 32 vCPUs, load ~20–26, steal 5–6%. PipeWire ran `SCHED_OTHER`, nice 0.
  A fullscreen static image stopped the glitches. No realtime scheduling
  comparison recorded.

[July 2 reboot](https://github.com/agentydragon/ducktape/blob/c0a0206f1d/debug/atlas/gpu_strategy.md#post-reboot-checklist-wyrm2--run-2026-07-02)
— `nvidia-drm.modeset=0`, both 5090s idle, GNOME Shell on Mesa VirGL.
No post-reboot audio result here. [Direct display](../../direct_display_bringup/README.md#design)
requires NVIDIA modesetting and excludes virtio from Mutter. The
[VirGL typing measurements](../lag/README.md) came from VM 100.
