import Adw from "gi://Adw";
import Gio from "gi://Gio";

import { ExtensionPreferences } from "resource:///org/gnome/Shell/Extensions/js/extensions/prefs.js";

export default class QuotaPreferences extends ExtensionPreferences {
  fillPreferencesWindow(window) {
    const settings = this.getSettings();
    const page = new Adw.PreferencesPage({ title: "Panel", icon_name: "view-more-symbolic" });
    const group = new Adw.PreferencesGroup({ title: "Pace" });
    const row = new Adw.SwitchRow({ title: "Show “pp” after pace", subtitle: "On: +21 pp · Off: +21" });
    settings.bind("panel-show-pace-unit", row, "active", Gio.SettingsBindFlags.DEFAULT);
    group.add(row);
    page.add(group);
    window.add(page);

    const popupPage = new Adw.PreferencesPage({ title: "Popup", icon_name: "view-list-symbolic" });
    const popupGroup = new Adw.PreferencesGroup({ title: "Quota windows" });
    const exhaustion = new Adw.SwitchRow({
      title: "Use 📉 for exhaustion forecasts",
      subtitle: "On: 📉 ~2d 17h · Off: 0% left in ~2d 17h",
    });
    settings.bind("popup-use-exhaustion-icon", exhaustion, "active", Gio.SettingsBindFlags.DEFAULT);
    popupGroup.add(exhaustion);
    const reset = new Adw.SwitchRow({ title: "Show “in” before reset", subtitle: "On: ↻ in 4d 2h · Off: ↻ 4d 2h" });
    settings.bind("popup-show-reset-in", reset, "active", Gio.SettingsBindFlags.DEFAULT);
    popupGroup.add(reset);
    popupPage.add(popupGroup);
    window.add(popupPage);
  }
}
