import GLib from "gi://GLib";
import { exportTestControl } from "./dbus.js";

// Screenshot crops use rounded screen coordinates, including any actor transforms.
export function actorGeometry(actor: {
  get_transformed_position(): [number, number];
  get_transformed_size(): [number, number];
}): [number, number, number, number] {
  const [x, y] = actor.get_transformed_position();
  const [width, height] = actor.get_transformed_size();
  return [Math.round(x), Math.round(y), Math.round(width), Math.round(height)];
}

// Layout evidence for one actor subtree: screen box, allocation and width request of every actor.
// `preferredWidth` is [minimum, natural] for an unconstrained height.
export function actorTree(actor: any): any {
  // Actors that are not on screen report NaN geometry, which JSON would turn into null.
  const [x, y, width, height] = actorGeometry(actor).map((value) => (Number.isFinite(value) ? value : 0));
  const [minimumWidth, naturalWidth] = actor.get_preferred_width(-1);
  return {
    type: actor.constructor.name,
    styleClass: actor.style_class ?? "",
    text: typeof actor.get_text === "function" ? actor.get_text() : "",
    visible: actor.visible,
    x,
    y,
    width,
    height,
    preferredWidth: [Math.round(minimumWidth), Math.round(naturalWidth)],
    children: actor.get_children().map(actorTree),
  };
}

// The caller gates this interface on fixture or test mode. Both test interfaces are exported on one object path.
export function exportShellTest(
  filename: string,
  menu: any,
  methods: Record<string, (...args: never[]) => unknown>
): () => void {
  return exportTestControl(filename, methods, [
    {
      filename: "shell-test-common.xml",
      methods: {
        OpenMenu: () => menu.open(false),
        CloseMenu: () => menu.close(false),
        GetMenuGeometry: () => actorGeometry(menu.actor),
        GetActorTree: () => JSON.stringify(actorTree(menu.actor)),
        WaitForPaintAsync(_params: unknown, invocation: { return_value(value: unknown): void }): void {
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
      },
    },
  ]);
}
