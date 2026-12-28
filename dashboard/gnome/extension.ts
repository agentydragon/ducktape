import Gio from "gi://Gio";
import GLib from "gi://GLib";

import { Extension } from "resource:///org/gnome/shell/extensions/extension.js";
import * as Main from "resource:///org/gnome/shell/ui/main.js";

import { QuotaIndicator } from "./quota.js";
import { DashboardSession } from "./session.js";
import { DASHBOARD_SCHEMA } from "./settings.js";
import { PlaidSpendIndicator } from "./spend.js";

export default class DashboardExtension extends Extension {
  private _session: DashboardSession | null = null;
  private _quota: QuotaIndicator | null = null;
  private _spend: PlaidSpendIndicator | null = null;

  enable(): void {
    const busAddress = GLib.getenv("DASHBOARD_DEVKIT_HOST_BUS_ADDRESS");
    const settings = this.getSettings(DASHBOARD_SCHEMA);
    const openPreferences = () => this.openPreferences();
    this._session = new DashboardSession(busAddress);
    this._quota = new QuotaIndicator(settings, this.path, openPreferences, busAddress, this._session);
    this._spend = new PlaidSpendIndicator(settings, openPreferences, busAddress, this._session);
    for (const [id, indicator, showKey] of [
      ["quota", this._quota, "quota-show-indicator"],
      ["spend", this._spend, "spend-show-indicator"],
    ]) {
      // Empty panel-position uses the Shell default (right panel box).
      // A named box appends the indicator to that box instead.
      const box = settings.get_string("panel-position");
      Main.panel.addToStatusArea(`${this.uuid}-${id}`, indicator, box ? -1 : undefined, box || undefined);
      settings.bind(showKey, indicator, "visible", Gio.SettingsBindFlags.GET);
    }
  }

  disable(): void {
    this._quota?.destroy();
    this._spend?.destroy();
    this._quota = null;
    this._spend = null;
    this._session?.destroy();
    this._session = null;
  }
}
