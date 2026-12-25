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
const pendingHistory = [];
daemon.run(
  {
    Status: "ready",
    LastError: "",
    GetPaceHistoryAsync(_parameters, invocation) {
      pendingHistory.push({ invocation, history });
    },
  },
  {
    SetHistory(value) {
      history = value;
    },
    GetHistoryPending() {
      return String(pendingHistory.length);
    },
    ReleaseGetHistory() {
      const pending = pendingHistory.shift();
      if (!pending) throw new Error("no GetPaceHistory reply is pending");
      pending.invocation.return_value(new GLib.Variant("(s)", [pending.history]));
    },
    SetTiming(lastAttemptAt, nextRetryAt) {
      daemon.setTiming("works.allegedly.Dashboard.Spend1", lastAttemptAt, nextRetryAt);
    },
  }
);
