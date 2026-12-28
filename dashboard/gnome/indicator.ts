import GObject from "gi://GObject";

import GLib from "gi://GLib";
import type * as GioTypes from "gi://Gio";

import { ViewDaemon } from "../../gnome/dbus.js";
import { dashboardStatusText } from "./status.js";
import { DashboardViewLifecycle } from "./lifecycle.js";
import * as PanelMenu from "resource:///org/gnome/shell/ui/panelMenu.js";

// Shared scaffolding for the dashboard panel indicators. Subclasses supply
// the ViewDaemon configuration and their own panel/popup rendering; daemon
// connection, stream-state fields, and teardown live here.
class DashboardIndicatorBase extends PanelMenu.Button {
  protected _settings!: GioTypes.Settings;
  protected _openPreferences!: () => void;
  protected _session: unknown = null;
  protected _viewLifecycle!: DashboardViewLifecycle;
  protected _destroyed = false;
  protected _status = "starting";
  protected _remoteView = "";
  protected _error = "";
  protected _hasView = false;
  protected _sourceHealth = "unknown";
  protected _sourceDetail = "";
  protected _observedAt = 0;
  protected _freshness = "unknown";
  protected _lastAttemptAt = 0;
  protected _nextRetryAt = 0;
  protected _menuOpenId: number | null = null;
  protected _settingsChangedId: number | null = null;
  protected _tickId = 0;
  protected _daemon!: ViewDaemon;
  protected _invalidViewDetail = "";
  protected _canRefreshHistory?: () => boolean;
  protected _onPropertiesRead?: (couldRefreshHistory: boolean) => void;
  protected _onAcceptedView?: (accepted: { view: Record<string, unknown>; status: string | null }) => void;
  protected _onInvalidView?: (error: unknown) => void;
  protected _render(): void {
    throw new Error("subclass must implement _render");
  }
  protected _unexportTestInterface: (() => void) | null = null;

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
    this._daemon = new ViewDaemon(daemon);
  }

  _connectDaemon(): void {
    this._daemon.connect();
  }

  _readProperties(proxy: GioTypes.DBusProxy, lastAttemptAt: number, nextRetryAt: number): void {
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
      this._onAcceptedView?.(accepted);
      this._render();
      return;
    }
    this._error = (accepted.error as { message?: string } | null)?.message ?? String(accepted.error);
    this._sourceHealth = "unavailable";
    this._sourceDetail = this._invalidViewDetail;
    this._freshness = this._hasView ? "cached" : "unknown";
    this._onInvalidView?.(accepted.error);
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
