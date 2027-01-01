import * as Main from "resource:///org/gnome/shell/ui/main.js";

export default class HideClock {
  enable(): void {
    Main.panel.statusArea.dateMenu.hide();
  }

  disable(): void {
    Main.panel.statusArea.dateMenu.show();
  }
}
