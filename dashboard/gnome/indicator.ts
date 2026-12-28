import GObject from "gi://GObject";

import GLib from "gi://GLib";
import type * as GioTypes from "gi://Gio";

import { ViewDaemon } from "./dbus.js";
import { dashboardStatusText } from "./status.js";
import { DashboardViewLifecycle } from "./lifecycle.js";
import * as PanelMenu from "resource:///org/gnome/shell/ui/panelMenu.js";

// Shared scaffolding for the dashboard panel indicators. Subclasses supply
// the ViewDaemon configuration and their own panel/popup rendering; daemon
// connection, stream-state fields, and teardown live here.
class DashboardIndicatorBase extends PanelMenu.Button {
  // `declare` fields emit no JS: GJS runs _init before class-field
  // initializers, so initializers here would clobber _init's assignments.
  // All initialization lives in _init below.
  declare protected _settings: GioTypes.Settings;
  declare protected _openPreferences: () => void;
  declare protected _session: unknown;
  declare protected _viewLifecycle: DashboardViewLifecycle;
  declare protected _destroyed: boolean;
  declare protected _status: string;
  declare protected _remoteView: string;
  declare protected _error: string;
  declare protected _hasView: boolean;
  declare protected _sourceHealth: string;
  declare protected _sourceDetail: string;
  declare protected _observedAt: number;
  declare protected _freshness: string;
  declare protected _lastAttemptAt: number;
  declare protected _nextRetryAt: number;
  declare protected _menuOpenId: number | null;
  declare protected _settingsChangedId: number | null;
  declare protected _tickId: number;
  declare protected _daemon: ViewDaemon;
  declare protected _invalidViewDetail: string;
  declare protected _unexportTestInterface: (() => void) | null;

  protected _canRefreshHistory(): boolean {
    return false;
  }

  protected _onPropertiesRead(_couldRefreshHistory: boolean): void {}

  protected _onAcceptedView(_accepted: { view: Record<string, unknown>; status: string | null }): void {}

  protected _onInvalidView(_error: unknown): void {}

  protected _render(): void {
    throw new Error("subclass must implement _render");
  }

  _init(
    title: string,
    settings: GioTypes.Settings,
    openPreferences: () => void,
    session: unknown,
    daemon: {
      name: string;
      path: string;
      interfaceFile: string;
      busAddress: string | null;
      timeoutMs?: number;
      onView: (rawView: string) => void;
      onProperties: (proxy: GioTypes.DBusProxy, lastAttemptAt: number, nextRetryAt: number) => void;
      onOwnerChanged: (proxy: GioTypes.DBusProxy) => void;
      onConnectError: (error: unknown) => void;
      onReadError: (error: unknown) => void;
    }
  ): void {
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
    this._invalidViewDetail = "";
    this._daemon = new ViewDaemon(daemon);
  }

  _connectDaemon(): void {
    this._daemon.connect();
  }

  _readProperties(proxy: GioTypes.DBusProxy, lastAttemptAt: number, nextRetryAt: number): void {
    const couldRefreshHistory = this._canRefreshHistory();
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
    this._onPropertiesRead(couldRefreshHistory);
    this._render();
  }

  _setStreamState(status: string, error: unknown): void {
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
      this._error = error as string;
    }
    if (status !== "live" && status !== "offline") {
      this._sourceHealth = "unknown";
      this._sourceDetail = "";
      this._freshness = this._hasView ? "cached" : "unknown";
    }
    this._render();
  }

  _acceptView(
    rawView: unknown,
    validate: (view: Record<string, unknown>) => void,
    ignore?: (view: Record<string, unknown>) => boolean
  ): void {
    this._daemon.viewGetter.cancel();
    const accepted = this._viewLifecycle.accept(rawView, validate, ignore);
    if (accepted.kind === "empty" || accepted.kind === "placeholder") return;
    if (accepted.kind === "accepted") {
      if (accepted.status) this._status = accepted.status;
      this._hasView = true;
      this._remoteView = typeof rawView === "string" ? rawView : "";
      this._onAcceptedView(accepted);
      this._render();
      return;
    }
    this._error = (accepted.error as { message?: string } | null)?.message ?? String(accepted.error);
    this._sourceHealth = "unavailable";
    this._sourceDetail = this._invalidViewDetail;
    this._freshness = this._hasView ? "cached" : "unknown";
    this._onInvalidView(accepted.error);
    this._render();
  }

  _statusText(hasView: boolean, nowSeconds: number): string {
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

  _startTick(callback: () => void): void {
    if (this._tickId) return;
    this._tickId = GLib.timeout_add_seconds(GLib.PRIORITY_DEFAULT, 1, () => {
      if (this._destroyed) {
        return GLib.SOURCE_REMOVE;
      }
      callback();
      return GLib.SOURCE_CONTINUE;
    });
  }

  _stopTick(): void {
    if (!this._tickId) return;
    GLib.source_remove(this._tickId);
  }

  destroy(): void {
    this._destroyed = true;
    this._stopTick();
    this._daemon?.destroy();
    if (this._settingsChangedId) {
      try {
        this._settings.disconnect(this._settingsChangedId);
      } catch {
        // Settings object already gone; teardown continues.
      }
    }
    if (this._menuOpenId) {
      try {
        this.menu.disconnect(this._menuOpenId);
      } catch {
        // Menu already gone; teardown continues.
      }
    }
    this._unexportTestInterface?.();
    this._unexportTestInterface = null;
    super.destroy();
  }
}

export const DashboardIndicator: typeof DashboardIndicatorBase = GObject.registerClass(DashboardIndicatorBase);

export function decodeBytes(bytes: Uint8Array | { get_data(): Uint8Array }): string {
  return new TextDecoder().decode("get_data" in bytes ? bytes.get_data() : bytes);
}
