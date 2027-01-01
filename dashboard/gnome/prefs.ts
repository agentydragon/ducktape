import Adw from "gi://Adw";
import Gio from "gi://Gio";
import Gdk from "gi://Gdk";
import Gtk from "gi://Gtk";

import { ExtensionPreferences } from "resource:///org/gnome/Shell/Extensions/js/extensions/prefs.js";
import { panelOrder } from "./spend/panelOrder.js";
import { DASHBOARD_SCHEMA } from "./settings.js";

const ITEM_TITLES: Record<string, string> = {
  status: "Status icon",
  balance: "Available balance",
  "pace-window": "Pace window",
  pace: "Pace as percentage of leash",
  sparkline: "Rolling pace sparkline",
};

function visibilityGroup(settings: Gio.Settings, prefix: string): Adw.PreferencesGroup {
  const group = new Adw.PreferencesGroup({ title: "Indicator" });
  const row = new Adw.SwitchRow({ title: "Show in top bar" });
  settings.bind(`${prefix}-show-indicator`, row, "active", Gio.SettingsBindFlags.DEFAULT);
  group.add(row);
  const [, choices] = settings.settings_schema.get_key("panel-position").get_range().recursiveUnpack();
  const labels: Record<string, string> = { "": "Default (right)", left: "Left", center: "Center", right: "Right" };
  const positionRow = new Adw.ComboRow({
    title: "Panel position",
    subtitle: "Applies when the extension is restarted",
    model: Gtk.StringList.new(choices.map((value) => labels[value] ?? value)),
  });
  const readPosition = () => {
    positionRow.selected = choices.indexOf(settings.get_string("panel-position"));
  };
  settings.connect("changed::panel-position", readPosition);
  readPosition();
  positionRow.connect("notify::selected", () => {
    if (choices[positionRow.selected] !== undefined)
      settings.set_string("panel-position", choices[positionRow.selected]);
  });
  group.add(positionRow);
  return group;
}

function addQuotaPage(
  window: { add(page: unknown): void; connect(signal: string, callback: () => void): number },
  settings: Gio.Settings
): void {
  const page = new Adw.PreferencesPage({ title: "AI Quotas", icon_name: "preferences-system-time-symbolic" });
  page.add(visibilityGroup(settings, "quota"));
  const group = new Adw.PreferencesGroup({ title: "Panel pace" });
  const row = new Adw.SwitchRow({ title: "Show “pp” after pace", subtitle: "On: +21 pp · Off: +21" });
  settings.bind("quota-panel-show-pace-unit", row, "active", Gio.SettingsBindFlags.DEFAULT);
  group.add(row);
  page.add(group);

  const popupGroup = new Adw.PreferencesGroup({ title: "Quota windows" });
  const exhaustion = new Adw.SwitchRow({
    title: "Use 📉 for exhaustion forecasts",
    subtitle: "On: 📉 ~2d 17h · Off: 0% left in ~2d 17h",
  });
  settings.bind("quota-popup-use-exhaustion-icon", exhaustion, "active", Gio.SettingsBindFlags.DEFAULT);
  popupGroup.add(exhaustion);
  const reset = new Adw.SwitchRow({ title: "Show “in” before reset", subtitle: "On: ↻ in 4d 2h · Off: ↻ 4d 2h" });
  settings.bind("quota-popup-show-reset-in", reset, "active", Gio.SettingsBindFlags.DEFAULT);
  popupGroup.add(reset);
  page.add(popupGroup);
  window.add(page);
}

function addSpendPage(
  window: { add(page: unknown): void; connect(signal: string, callback: () => void): number },
  settings: Gio.Settings
): void {
  const handlers: number[] = [];
  function dayChoice(key: string, properties: { title: string; subtitle?: string }): Adw.ComboRow {
    const [, choices] = settings.settings_schema.get_key(key).get_range().recursiveUnpack();
    const row = new Adw.ComboRow({
      ...properties,
      model: Gtk.StringList.new(choices.map((value) => `${parseInt(value, 10)} days`)),
    });
    const read = () => {
      row.selected = choices.indexOf(settings.get_string(key));
    };
    handlers.push(settings.connect(`changed::${key}`, read));
    read();
    row.connect("notify::selected", () => {
      if (choices[row.selected] !== undefined) settings.set_string(key, choices[row.selected]);
    });
    return row;
  }
  const page = new Adw.PreferencesPage({ title: "Spending", icon_name: "view-list-symbolic" });
  page.add(visibilityGroup(settings, "spend"));
  const group = new Adw.PreferencesGroup({
    title: "Panel items",
    description: "Choose and arrange the compact items shown in the top bar.",
  });
  const windowGroup = new Adw.PreferencesGroup({ title: "Pace window" });
  windowGroup.add(dayChoice("spend-pace-window", { title: "Rolling average" }));
  const [, paceFormats] = settings.settings_schema.get_key("spend-pace-format").get_range().recursiveUnpack();
  const paceFormatRow = new Adw.ComboRow({
    title: "Pace format",
    subtitle: "Percentage of the leash (123%) or signed offset from it (+23 / -30)",
    model: Gtk.StringList.new(paceFormats.map((value) => (value === "offset" ? "Offset from leash" : "Percentage"))),
  });
  const readPaceFormat = () => {
    paceFormatRow.selected = paceFormats.indexOf(settings.get_string("spend-pace-format"));
  };
  handlers.push(settings.connect("changed::spend-pace-format", readPaceFormat));
  readPaceFormat();
  paceFormatRow.connect("notify::selected", () => {
    if (paceFormats[paceFormatRow.selected] !== undefined)
      settings.set_string("spend-pace-format", paceFormats[paceFormatRow.selected]);
  });
  windowGroup.add(paceFormatRow);
  const sparklineGroup = new Adw.PreferencesGroup({ title: "Sparkline" });
  sparklineGroup.add(
    dayChoice("spend-sparkline-history-days", {
      title: "Time shown",
      subtitle: "Separate from the rolling average period",
    })
  );
  const anchorRow = new Adw.SwitchRow({
    title: "Start vertical scale at zero",
    subtitle: "Turn off to fit the displayed history",
  });
  settings.bind("spend-sparkline-anchor-zero", anchorRow, "active", Gio.SettingsBindFlags.DEFAULT);
  sparklineGroup.add(anchorRow);
  const leashRow = new Adw.SwitchRow({ title: "Show the daily leash line" });
  settings.bind("spend-sparkline-show-leash", leashRow, "active", Gio.SettingsBindFlags.DEFAULT);
  sparklineGroup.add(leashRow);
  const colorRow = new Adw.ActionRow({ title: "Leash line color", subtitle: "Defaults to the panel text color" });
  const colorButton = new Gtk.ColorDialogButton({
    dialog: new Gtk.ColorDialog({ title: "Leash line color", with_alpha: false }),
    valign: Gtk.Align.CENTER,
  });
  const resetColor = new Gtk.Button({ label: "Reset", valign: Gtk.Align.CENTER });
  let updatingColor = false;
  const updateColor = () => {
    const color = new Gdk.RGBA();
    if (!color.parse(settings.get_string("spend-sparkline-leash-color"))) color.parse("#ffffff");
    updatingColor = true;
    colorButton.rgba = color;
    updatingColor = false;
  };
  colorButton.connect("notify::rgba", () => {
    if (updatingColor) return;
    const color = colorButton.rgba;
    const hex = [color.red, color.green, color.blue]
      .map((component) =>
        Math.round(component * 255)
          .toString(16)
          .padStart(2, "0")
      )
      .join("");
    settings.set_string("spend-sparkline-leash-color", `#${hex}`);
  });
  resetColor.connect("clicked", () => settings.reset("spend-sparkline-leash-color"));
  settings.bind("spend-sparkline-show-leash", colorRow, "sensitive", Gio.SettingsBindFlags.GET);
  colorRow.add_suffix(colorButton);
  colorRow.add_suffix(resetColor);
  sparklineGroup.add(colorRow);
  page.add(group);
  page.add(windowGroup);
  page.add(sparklineGroup);
  window.add(page);

  let rows: Adw.ActionRow[] = [];
  const rebuild = () => {
    for (const row of rows) group.remove(row);
    rows = [];
    const order = panelOrder(settings);
    const visible = settings.get_strv("spend-panel-visible");
    sparklineGroup.sensitive = visible.includes("sparkline");
    for (const [index, id] of order.entries()) {
      const row = new Adw.ActionRow({ title: ITEM_TITLES[id] ?? id });
      const enabled = new Gtk.Switch({ active: visible.includes(id), valign: Gtk.Align.CENTER });
      enabled.connect("notify::active", () => {
        const selected = new Set(settings.get_strv("spend-panel-visible"));
        if (enabled.active) selected.add(id);
        else selected.delete(id);
        settings.set_strv("spend-panel-visible", [...selected]);
      });
      for (const [delta, icon, tooltip] of [
        [-1, "go-up-symbolic", "Move up"],
        [1, "go-down-symbolic", "Move down"],
      ] as const) {
        const button = new Gtk.Button({ icon_name: icon, tooltip_text: tooltip, valign: Gtk.Align.CENTER });
        button.sensitive = index + delta >= 0 && index + delta < order.length;
        button.connect("clicked", () => {
          const updated = [...order];
          [updated[index], updated[index + delta]] = [updated[index + delta], updated[index]];
          settings.set_strv("spend-panel-order", updated);
        });
        row.add_suffix(button);
      }
      row.add_suffix(enabled);
      group.add(row);
      rows.push(row);
    }
  };
  handlers.push(
    settings.connect("changed::spend-panel-order", rebuild),
    settings.connect("changed::spend-panel-visible", rebuild),
    settings.connect("changed::spend-sparkline-leash-color", updateColor)
  );
  // GSettings reports changes only for keys read after connecting a handler.
  rebuild();
  updateColor();
  window.connect("close-request", () => {
    for (const handler of handlers) settings.disconnect(handler);
    return false;
  });
}

export default class DashboardPreferences extends ExtensionPreferences {
  fillPreferencesWindow(window: {
    set_default_size(width: number, height: number): void;
    add(page: unknown): void;
    connect(signal: string, callback: () => void): number;
  }): void {
    window.set_default_size(640, 760);
    const settings = this.getSettings(DASHBOARD_SCHEMA);
    addSpendPage(window, settings);
    addQuotaPage(window, settings);
  }
}
