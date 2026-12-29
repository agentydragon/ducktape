import GLib from "gi://GLib";
import { FakeViewDaemon } from "./gnome-fake-daemon.js";
const name = "works.allegedly.Dashboard";
const path = "/works/allegedly/Dashboard/Quota";
const daemon = new FakeViewDaemon({
  name,
  path,
  interfaceFile: "quota.xml",
  initialView: JSON.stringify({ fetched_at: "2026-10-18T12:00:00Z", providers: [] }),
});
let loginCalls = 0;
daemon.run(
  {
    Status: "live",
    LastError: "",
    SourceHealth: "healthy",
    SourceDetail: "",
    ObservedAt: 1792324800,
    Freshness: "current",
  },
  {
    GetLoginCalls: () => loginCalls,
    EmitStreamStatus(status: string, error: string) {
      daemon.emitProperties("works.allegedly.Dashboard.Quota1", {
        Status: new GLib.Variant("s", status),
        LastError: new GLib.Variant("s", error),
      });
    },
    EmitSourceState(health: string, detail: string, observedAt: number, freshness: string) {
      daemon.emitProperties("works.allegedly.Dashboard.Quota1", {
        SourceHealth: new GLib.Variant("s", health),
        SourceDetail: new GLib.Variant("s", detail),
        ObservedAt: new GLib.Variant("d", observedAt),
        Freshness: new GLib.Variant("s", freshness),
      });
    },
  },
  {
    Login() {
      loginCalls += 1;
    },
  }
);
