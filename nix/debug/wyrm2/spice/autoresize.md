# SPICE window resize on Wyrm2

2026-07-02, GNOME 49 Wayland on virtual display. [Current seat](../direct_display_bringup/README.md#design).

`remote-viewer` resize → QEMU changes the preferred mode of `Virtual-1`.
Check `is-preferred` in `org.gnome.Mutter.DisplayConfig.GetCurrentState`
or the first entry in `/sys/class/drm/card*-Virtual-1/modes`.

- Preferred mode changes but resolution stays fixed — check
  `~/.config/monitors.xml`. Settings → Displays saves an explicit mode
  that overrides window following. Useful for fixed-resolution streaming.
- Restore window following — preserve the file and its backup, then move
  the saved configuration aside for the next GNOME login. This also
  affects other saved monitor layouts. Mutter caches settings until logout.
- `spice-vdagent` logged `Found monitor Virtual-1 with geometry …` only
  after applying a mode. Silence alone can't locate the failure.
