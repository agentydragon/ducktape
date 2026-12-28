import Gio from "gi://Gio";
import GLib from "gi://GLib";

import { Extension } from "resource:///org/gnome/shell/extensions/extension.js";
import * as Main from "resource:///org/gnome/shell/ui/main.js";

import { QuotaIndicator } from "./quota.js";
import { DashboardSession } from "./session.js";
import { SPEND_SCHEMA, QUOTA_SCHEMA } from "./settings.js";
import { PlaidSpendIndicator } from "./spend.js";

export default class DashboardExtension extends Extension {
  enable() {
    const busAddress = GLib.getenv("DASHBOARD_DEVKIT_HOST_BUS_ADDRESS");
    const quotaSettings = this.getSettings(QUOTA_SCHEMA);
    const spendSettings = this.getSettings(SPEND_SCHEMA);
    const openPreferences = () => this.openPreferences();
    this._session = new DashboardSession(busAddress);
    this._quota = new QuotaIndicator(quotaSettings, this.path, openPreferences, busAddress, this._session);
    this._spend = new PlaidSpendIndicator(spendSettings, openPreferences, busAddress, this._session);
    for (const [id, indicator, settings] of [
      ["quota", this._quota, quotaSettings],
      ["spend", this._spend, spendSettings],
    ]) {
      // Empty panel-position uses the Shell default (right panel box).
      // A named box appends the indicator to that box instead.
      const box = settings.get_string("panel-position");
      Main.panel.addToStatusArea(`${this.uuid}-${id}`, indicator, box ? -1 : undefined, box || undefined);
      settings.bind("show-indicator", indicator, "visible", Gio.SettingsBindFlags.GET);
    }
  }

  disable() {
    this._quota?.destroy();
    this._spend?.destroy();
    this._quota = null;
    this._spend = null;
    this._session?.destroy();
    this._session = null;
  }
}
