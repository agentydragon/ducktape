import { FakeViewDaemon } from "./gnome-fake-daemon.js";
import GLib from "gi://GLib";
const name = "works.allegedly.Dashboard";
const path = "/works/allegedly/Dashboard/Spend";
const daemon = new FakeViewDaemon({
  name,
  path,
  interfaceFile: "spend.xml",
  initialView: JSON.stringify({
    generated_at: "2026-10-15T12:00:00Z",
    spending: { status: "unconfigured" },
    cards: [{ spend_minor_units: 1000, currency: "USD" }],
  }),
});
let history = "null";
const pendingHistory: { invocation: { return_value(v: unknown): void }; history: string }[] = [];
daemon.run(
  {
    Status: "live",
    LastError: "",
    SourceHealth: "healthy",
    SourceDetail: "",
    ObservedAt: 1792065600,
    Freshness: "current",
    GetPaceHistoryAsync(_parameters: unknown, invocation: { return_value(v: unknown): void }) {
      pendingHistory.push({ invocation, history });
    },
  },
  {
    SetHistory(value: string) {
      history = value;
    },
    EmitSourceState(health: string, detail: string, observedAt: number, freshness: string) {
      daemon.emitProperties("works.allegedly.Dashboard.Spend1", {
        SourceHealth: new GLib.Variant("s", health),
        SourceDetail: new GLib.Variant("s", detail),
        ObservedAt: new GLib.Variant("d", observedAt),
        Freshness: new GLib.Variant("s", freshness),
      });
    },
    GetHistoryPending() {
      return String(pendingHistory.length);
    },
    ReleaseGetHistory() {
      const pending = pendingHistory.shift();
      if (!pending) throw new Error("no GetPaceHistory reply is pending");
      pending.invocation.return_value(new GLib.Variant("(s)", [pending.history]));
    },
    SetTiming(lastAttemptAt: number, nextRetryAt: number) {
      daemon.setTiming("works.allegedly.Dashboard.Spend1", lastAttemptAt, nextRetryAt);
    },
  }
);
