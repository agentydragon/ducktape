# On-screen keyboard flicker on Rugged

On 2026-12-11, rugged was running GNOME Shell 51.1 on Wayland with Pop Shell. After turning off **Accessibility → Screen Keyboard**, tapping the affected GNOME Terminal window still opened the automatic on-screen keyboard. It often disappeared after one or two letters. A plain shell tab in the same window also reproduced the symptom.

With Pop Shell's **Tile Windows** off, the full-screen Codex terminal accepted on-screen typing normally. With tiling on, the flicker returned. Turning off tiling is the verified workaround for this terminal and session.

A simultaneous Linux input and GNOME Shell trace captured two dismissal patterns:

- In repeated terminal flickers, touch mode stayed active and Shell recorded no change of pointing device or input-panel hide request at dismissal. Several closes started roughly 650 ms after the keyboard opened, followed by about 150 ms before the keyboard box disappeared. The terminal remained focused in several of these cases.
- In one separate dismissal, the USB keyboard's mouse interface emitted horizontal motion. Shell switched to it as the last pointing device and removed the keyboard box without the usual close sequence. A separate touchscreen tap test showed no input on the EETI controller's mouse interface during reproduced flicker.

GNOME Shell 51.1 closes the keyboard in response to certain focused-window movements. The Pop Shell toggle makes window movement a candidate for the repeated closes. The capture recorded neither window geometry nor the call site for each close. To confirm the mechanism, capture focused-window position and size changes alongside the Shell keyboard close call stack under both tiling settings. [GNOME Shell keyboard implementation](https://github.com/GNOME/gnome-shell/blob/51.1/js/ui/keyboard.js#L1662)

Similar flicker at the **GDM login screen** remains unexplained. The trace and tiling comparison covered the logged-in desktop session only.

## Tablet use and upstream reports

Use the top-bar **Tile Windows** toggle when switching to touch-only use. Pop Shell also supports floating a single window with **Super+G** and persistent **Floating Windows Exceptions**. Those options were discussed but were not tested on Rugged. The operator preferred turning tiling off during touch-only use over managing floating windows. Automatically toggling tiling remains an idea pending verification of a reliable tablet-mode signal on Rugged. [Pop Shell floating-window documentation](https://github.com/pop-os/shell#customizing-the-floating-window-list)

A search of Pop Shell's issue tracker found no matching report or upstream fix for the tiling-dependent dismissal. Issue #1252 reports unreliable Enter and Shift taps on an older Pop!_OS release, including at login. It does not describe keyboard dismissal linked to tiling. [Pop Shell issue #1252](https://github.com/pop-os/shell/issues/1252)
