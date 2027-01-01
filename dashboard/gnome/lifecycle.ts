import { readDashboardProperties, type DaemonProxy, type DashboardProperties } from "./status.js";

export type AcceptResult =
  | { kind: "empty" }
  | { kind: "placeholder"; view: Record<string, unknown> }
  | { kind: "accepted"; view: Record<string, unknown>; status: string | null }
  | { kind: "invalid"; error: unknown };

// The quota and spending indicators share one daemon transport and view contract.
// Keep connection transitions and the restart placeholder barrier in one place;
// each indicator still validates its own payload shape.
export class DashboardViewLifecycle {
  private _awaitingView = true;
  private _daemonStatus = "starting";

  constructor() {
    // The initial proxy can already have an owner and report live before
    // GetView returns. Treat that interval like a daemon restart.
  }

  ownerChanged(): void {
    this._awaitingView = true;
  }

  reset(status: string = "starting"): void {
    this._awaitingView = false;
    this._daemonStatus = status;
  }

  readProperties(
    proxy: DaemonProxy,
    lastAttemptAt: number,
    nextRetryAt: number,
    { hasView, previousObservedAt = 0 }: { hasView: boolean; previousObservedAt?: number }
  ): DashboardProperties {
    const properties = readDashboardProperties(proxy, lastAttemptAt, nextRetryAt, { hasView, previousObservedAt });
    this._daemonStatus = properties.status;
    // An unavailable source can report health without ever sending a view.
    const pending = this._awaitingView && properties.status === "live" && properties.sourceHealth !== "unavailable";
    return { ...properties, status: pending ? "connecting" : properties.status };
  }

  transportFailure(
    error: unknown,
    hasView: boolean
  ): Pick<DashboardProperties, "status" | "lastError" | "sourceHealth" | "sourceDetail" | "freshness"> {
    return {
      status: "offline",
      lastError: (error as { message?: string } | null)?.message ?? String(error),
      sourceHealth: "unknown",
      sourceDetail: "",
      freshness: hasView ? "cached" : "unknown",
    };
  }

  accept(
    rawView: unknown,
    validate: (view: Record<string, unknown>) => void,
    ignore: (view: Record<string, unknown>) => boolean = () => false
  ): AcceptResult {
    if (typeof rawView !== "string" || rawView.length === 0) return { kind: "empty" };
    try {
      const view = JSON.parse(rawView) as Record<string, unknown>;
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
