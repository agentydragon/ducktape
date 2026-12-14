import * as Main from "resource:///org/gnome/shell/ui/main.js";

export default class HideClock {
  enable() {
    Main.panel.statusArea.dateMenu.hide();
  }

  disable() {
    Main.panel.statusArea.dateMenu.show();
  }
}
