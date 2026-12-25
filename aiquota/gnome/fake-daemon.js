import Gio from "gi://Gio";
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
    Status: "connected",
    LastError: "",
    Login() {
      loginCalls += 1;
    },
  },
  {
    GetLoginCalls: () => loginCalls,
    EmitStreamStatus(status, error) {
      Gio.DBus.session.emit_signal(
        null,
        path,
        "org.freedesktop.DBus.Properties",
        "PropertiesChanged",
        new GLib.Variant("(sa{sv}as)", [
          "works.allegedly.Dashboard.Quota1",
          { Status: new GLib.Variant("s", status), LastError: new GLib.Variant("s", error) },
          [],
        ])
      );
    },
  }
);
