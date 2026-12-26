import { readDashboardProperties } from "./status.js";

// The quota and spending indicators share one daemon transport and view contract.
// Keep connection transitions and the restart placeholder barrier in one place;
// each indicator still validates its own payload shape.
export class DashboardViewLifecycle {
  constructor() {
    // The initial proxy can already have an owner and report live before
    // GetView returns. Treat that interval like a daemon restart.
    this._awaitingView = true;
    this._daemonStatus = "starting";
  }

  ownerChanged() {
    this._awaitingView = true;
  }

  reset(status = "starting") {
    this._awaitingView = false;
    this._daemonStatus = status;
  }

  readProperties(proxy, lastAttemptAt, nextRetryAt, { hasView, previousObservedAt = 0 }) {
    const properties = readDashboardProperties(proxy, lastAttemptAt, nextRetryAt, { hasView, previousObservedAt });
    this._daemonStatus = properties.status;
    // An unavailable source can report health without ever sending a view.
    const pending = this._awaitingView && properties.status === "live" && properties.sourceHealth !== "unavailable";
    return { ...properties, status: pending ? "connecting" : properties.status };
  }

  transportFailure(error, hasView) {
    return {
      status: "offline",
      lastError: error?.message ?? String(error),
      sourceHealth: "unknown",
      sourceDetail: "",
      freshness: hasView ? "cached" : "unknown",
    };
  }

  accept(rawView, validate, ignore = () => false) {
    if (typeof rawView !== "string" || rawView.length === 0) return { kind: "empty" };
    try {
      const view = JSON.parse(rawView);
      validate(view);
      if (ignore(view)) return { kind: "placeholder", view };
      const status = this._awaitingView ? this._daemonStatus : null;
      this._awaitingView = false;
      return { kind: "accepted", view, status };
    } catch (error) {
      return { kind: "invalid", error };
    }
  }
}
