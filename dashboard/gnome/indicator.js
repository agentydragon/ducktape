import GObject from "gi://GObject";

import GLib from "gi://GLib";

import { ViewDaemon } from "./dbus.js";
import { dashboardStatusText } from "./status.js";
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
      this._status = "starting";
      this._remoteView = "";
      this._error = "";
      this._hasView = false;
      this._sourceHealth = "unknown";
      this._sourceDetail = "";
      this._observedAt = 0;
      this._freshness = "unknown";
      this._lastAttemptAt = 0;
      this._nextRetryAt = 0;
      this._menuOpenId = null;
      this._settingsChangedId = null;
      this._tickId = 0;
      this._daemon = new ViewDaemon(daemon);
    }

    _connectDaemon() {
      this._daemon.connect();
    }

    _readProperties(proxy, lastAttemptAt, nextRetryAt) {
      const couldRefreshHistory = this._canRefreshHistory?.() ?? false;
      const properties = this._viewLifecycle.readProperties(proxy, lastAttemptAt, nextRetryAt, {
        hasView: this._hasView,
        previousObservedAt: this._observedAt,
      });
      this._lastAttemptAt = properties.lastAttemptAt;
      this._nextRetryAt = properties.nextRetryAt;
      this._status = properties.status;
      this._error = properties.lastError;
      this._sourceHealth = properties.sourceHealth;
      this._sourceDetail = properties.sourceDetail;
      this._observedAt = properties.observedAt;
      this._freshness = properties.freshness;
      this._onPropertiesRead?.(couldRefreshHistory);
      this._render();
    }

    _setStreamState(status, error) {
      if (this._destroyed) return;
      if (status === "offline") {
        const state = this._viewLifecycle.transportFailure(error, this._hasView);
        this._status = state.status;
        this._error = state.lastError;
        this._sourceHealth = state.sourceHealth;
        this._sourceDetail = state.sourceDetail;
        this._freshness = state.freshness;
      } else {
        this._status = status;
        this._error = error;
      }
      if (status !== "live" && status !== "offline") {
        this._sourceHealth = "unknown";
        this._sourceDetail = "";
        this._freshness = this._hasView ? "cached" : "unknown";
      }
      this._render();
    }

    _acceptView(rawView, validate, ignore) {
      this._daemon.viewGetter.cancel();
      const accepted = this._viewLifecycle.accept(rawView, validate, ignore);
      if (accepted.kind === "empty" || accepted.kind === "placeholder") return;
      if (accepted.kind === "accepted") {
        if (accepted.status) this._status = accepted.status;
        this._hasView = true;
        this._remoteView = rawView;
        this._onAcceptedView?.(accepted);
        this._render();
        return;
      }
      this._error = accepted.error?.message ?? String(accepted.error);
      this._sourceHealth = "unavailable";
      this._sourceDetail = this._invalidViewDetail;
      this._freshness = this._hasView ? "cached" : "unknown";
      this._onInvalidView?.(accepted.error);
      this._render();
    }

    _statusText(hasView, nowSeconds) {
      return dashboardStatusText({
        status: this._status,
        hasView,
        sourceHealth: this._sourceHealth,
        sourceDetail: this._sourceDetail,
        freshness: this._freshness,
        observedAt: this._observedAt,
        lastAttemptAt: this._lastAttemptAt,
        nextRetryAt: this._nextRetryAt,
        nowSeconds,
      });
    }

    _startTick(callback) {
      if (this._tickId) return;
      this._tickId = GLib.timeout_add_seconds(GLib.PRIORITY_DEFAULT, 1, () => {
        if (this._destroyed) {
          this._tickId = 0;
          return GLib.SOURCE_REMOVE;
        }
        callback();
        return GLib.SOURCE_CONTINUE;
      });
    }

    _stopTick() {
      if (!this._tickId) return;
      GLib.source_remove(this._tickId);
      this._tickId = 0;
    }

    destroy() {
      this._destroyed = true;
      this._stopTick();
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

export function decodeBytes(bytes) {
  return new TextDecoder().decode(typeof bytes.get_data === "function" ? bytes.get_data() : bytes);
}
