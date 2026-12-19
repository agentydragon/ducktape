import GLib from "gi://GLib";
import { exportTestControl } from "./dbus.js";

// Screenshot crops use rounded screen coordinates, including any actor transforms.
export function actorGeometry(actor) {
  const [x, y] = actor.get_transformed_position();
  const [width, height] = actor.get_transformed_size();
  return [Math.round(x), Math.round(y), Math.round(width), Math.round(height)];
}

// Layout evidence for one actor subtree: screen box, allocation and width request of every actor.
// `preferredWidth` is [minimum, natural] for an unconstrained height.
export function actorTree(actor) {
  // Actors that are not on screen report NaN geometry, which JSON would turn into null.
  const [x, y, width, height] = actorGeometry(actor).map((value) => (Number.isFinite(value) ? value : 0));
  const [minimumWidth, naturalWidth] = actor.get_preferred_width(-1);
  return {
    type: actor.constructor.name,
    // Tests address actors by `name`, set with `actor.set_name`; it is empty for anonymous ones.
    name: actor.get_name() ?? "",
    styleClass: actor.style_class ?? "",
    text: typeof actor.get_text === "function" ? actor.get_text() : "",
    // Wrapped lines of a label's text; 0 for actors without text.
    lineCount: actor.clutter_text?.get_layout().get_line_count() ?? 0,
    visible: actor.visible,
    x,
    y,
    width,
    height,
    preferredWidth: [Math.round(minimumWidth), Math.round(naturalWidth)],
    children: actor.get_children().map(actorTree),
  };
}

// The panel indicator and the popup menu live in different parts of the shell's actor tree, so one
// synthetic root holds both.
function shellActorTree(menu) {
  return {
    type: "ShellTestRoot",
    name: "",
    styleClass: "",
    text: "",
    lineCount: 0,
    visible: true,
    x: 0,
    y: 0,
    width: 0,
    height: 0,
    preferredWidth: [0, 0],
    children: [actorTree(menu.sourceActor), actorTree(menu.actor)],
  };
}

function findNamedActor(root, name) {
  if (root.get_name() === name) return root;
  for (const child of root.get_children()) {
    const found = findNamedActor(child, name);
    if (found) return found;
  }
  return null;
}

function namedSubmenu(menu, name) {
  const actor = findNamedActor(menu.actor, name);
  if (!actor?.menu) throw new Error(`no submenu item named ${name}`);
  return actor;
}

// The caller gates this interface on fixture or test mode. `methods` implements the extension's own
// `shell-test.xml`; the controls shared by every extension are `shell-test-common.xml`, exported on
// the same object path. `reload(path)` loads a fixture view; `daemonOwner()` returns the bus name
// owner of the extension's daemon, or "".
export function exportShellTest(menu, { reload, daemonOwner }, methods) {
  return exportTestControl("shell-test.xml", methods, [
    {
      filename: "shell-test-common.xml",
      methods: {
        Reload: reload,
        GetDaemonOwner: daemonOwner,
        SetSubmenuOpen: (name, open) => {
          const item = namedSubmenu(menu, name);
          if (!item.visible) return false;
          if (open) item.menu.open(false);
          else item.menu.close(false);
          return item.menu.isOpen;
        },
        GetSubmenuOpen: (name) => namedSubmenu(menu, name).menu.isOpen,
        OpenMenu: () => menu.open(false),
        CloseMenu: () => menu.close(false),
        GetMenuGeometry: () => actorGeometry(menu.actor),
        GetActorTree: () => JSON.stringify(shellActorTree(menu)),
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
      },
    },
  ]);
}
