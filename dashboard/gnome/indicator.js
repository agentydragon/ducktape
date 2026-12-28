import GObject from "gi://GObject";

import { ViewDaemon } from "./dbus.js";
import { DashboardViewLifecycle } from "./lifecycle.js";
import * as PanelMenu from "resource:///org/gnome/shell/ui/panelMenu.js";

// Shared scaffolding for the dashboard panel indicators. Subclasses supply
// the ViewDaemon configuration and their own panel/popup rendering; daemon
// connection, stream-state fields, and teardown live here.
export const DashboardIndicator = GObject.registerClass(
  class DashboardIndicator extends PanelMenu.Button {
    _init(title, settings, openPreferences, session, daemon) {
      super._init(0.0, title, false);
      this._settings = settings;
      this._openPreferences = openPreferences;
      this._session = session;
      this._viewLifecycle = new DashboardViewLifecycle();
      this._destroyed = false;
      this._sourceHealth = "unknown";
      this._sourceDetail = "";
      this._observedAt = 0;
      this._freshness = "unknown";
      this._lastAttemptAt = 0;
      this._nextRetryAt = 0;
      this._menuOpenId = null;
      this._settingsChangedId = null;
      this._daemon = new ViewDaemon(daemon);
    }

    _connectDaemon() {
      this._daemon.connect();
    }

    destroy() {
      this._destroyed = true;
      this._daemon?.destroy();
      if (this._settingsChangedId) {
        try {
          this._settings.disconnect(this._settingsChangedId);
        } catch {
          // Settings object already gone; teardown continues.
        }
        this._settingsChangedId = null;
      }
      if (this._menuOpenId) {
        try {
          this.menu.disconnect(this._menuOpenId);
        } catch {
          // Menu already gone; teardown continues.
        }
        this._menuOpenId = null;
      }
      this._unexportTestInterface?.();
      this._unexportTestInterface = null;
      super.destroy();
    }
  }
);
