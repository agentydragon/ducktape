# Nix RBE Container Image TODOs

> This directory contains experimental image definitions. The published RBE
> container image is built from `devinfra/buildbuddy/images/rbe/`; its workflow and digest
> pin live in `.github/workflows/rbe-container-image.yml` and
> `devinfra/image_pins.json`. Do not add a second publishing path here.

## Image Size

- Add back commented-out packages (Xvfb, D-Bus, cpio, Chromium deps) —
  currently excluded to reduce image size
- Removed permanently: QEMU, dosfstools, mtools, fuse3, fuse,
  gobject-introspection, cairo.dev, dbus.dev (unused)
