import GLib from "gi://GLib";
import { exportTestControl } from "./dbus.js";

// Screenshot crops use rounded screen coordinates, including any actor transforms.
export function actorGeometry(actor) {
  const [x, y] = actor.get_transformed_position();
  const [width, height] = actor.get_transformed_size();
  return [Math.round(x), Math.round(y), Math.round(width), Math.round(height)];
}

// The caller gates this interface on fixture or test mode.
export function exportShellTest(menu, methods) {
  return exportTestControl("shell-test.xml", {
    ...methods,
    OpenMenu: () => menu.open(false),
    CloseMenu: () => menu.close(false),
    GetMenuGeometry: () => actorGeometry(menu.actor),
    WaitForPaintAsync(_params, invocation) {
      const signal = global.stage.connect("after-paint", () => {
        global.stage.disconnect(signal);
        // Reply once the shell has returned to the main loop after painting.
        GLib.idle_add(GLib.PRIORITY_DEFAULT_IDLE, () => {
          invocation.return_value(null);
          return GLib.SOURCE_REMOVE;
        });
      });
      global.stage.queue_redraw();
    },
  });
}
