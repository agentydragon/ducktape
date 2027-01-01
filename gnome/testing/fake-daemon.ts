import Gio from "gi://Gio";
import GLib from "gi://GLib";
import { exportTestControl, loadInterfaceXml } from "./dbus.js";

const SESSION_XML = `<?xml version="1.0"?>
<node>
  <interface name="works.allegedly.Dashboard.Session1">
    <method name="Login"/>
    <method name="Logout"/>
    <method name="Refresh"/>
    <method name="GetStatus"><arg name="status" type="s" direction="out"/></method>
    <method name="WaitForLoad"><arg name="status" type="s" direction="out"/></method>
    <method name="GetSnapshot">
      <arg name="status" type="s" direction="out"/>
      <arg name="quota" type="s" direction="out"/>
      <arg name="spend" type="s" direction="out"/>
    </method>
  </interface>
</node>`;

export class FakeViewDaemon {
  name: string;
  path: string;
  interfaceFile: string;
  currentView: string;
  lastAttemptAt = 0;
  nextRetryAt = 0;
  getCalls = 0;
  replies = 0;
  pendingViews: { invocation: { return_value(v: unknown): void }; view: string }[] = [];
  nameOwner = 0;
  loop: { run(): void; quit(): void };

  constructor({
    name,
    path,
    interfaceFile,
    initialView,
  }: {
    name: string;
    path: string;
    interfaceFile: string;
    initialView: string;
  }) {
    this.name = name;
    this.path = path;
    this.interfaceFile = interfaceFile;
    this.currentView = initialView;
    this.loop = GLib.MainLoop.new(null, false);
  }

  acquireName(): void {
    if (!this.nameOwner)
      this.nameOwner = Gio.bus_own_name(Gio.BusType.SESSION, this.name, Gio.BusNameOwnerFlags.NONE, null, null, null);
  }

  releaseName(): void {
    if (this.nameOwner) {
      Gio.bus_unown_name(this.nameOwner);
      this.nameOwner = 0;
    }
  }

  setTiming(interfaceName: string, lastAttemptAt: number, nextRetryAt: number): void {
    this.lastAttemptAt = lastAttemptAt;
    this.nextRetryAt = nextRetryAt;
    this.emitProperties(interfaceName, {
      LastAttemptAt: new GLib.Variant("d", lastAttemptAt),
      NextRetryAt: new GLib.Variant("d", nextRetryAt),
    });
  }

  emitProperties(interfaceName: string, changed: Record<string, unknown>): void {
    Gio.DBus.session.emit_signal(
      null,
      this.path,
      "org.freedesktop.DBus.Properties",
      "PropertiesChanged",
      new GLib.Variant("(sa{sv}as)", [interfaceName, changed, []])
    );
  }

  run(
    properties: Record<string, unknown>,
    controlMethods: Record<string, (...args: any[]) => unknown> = {},
    sessionMethods: Record<string, (...args: any[]) => unknown> = {}
  ): void {
    const daemon = this;
    const service = Gio.DBusExportedObject.wrapJSObject(loadInterfaceXml(this.interfaceFile), {
      ...properties,
      GetViewAsync(_parameters: unknown, invocation: { return_value(v: unknown): void }) {
        daemon.getCalls += 1;
        daemon.pendingViews.push({ invocation, view: daemon.currentView });
      },
      get LastAttemptAt() {
        return daemon.lastAttemptAt;
      },
      get NextRetryAt() {
        return daemon.nextRetryAt;
      },
    });
    const session = Gio.DBusExportedObject.wrapJSObject(SESSION_XML, {
      Login: (...args: any[]) => sessionMethods.Login?.(...args),
      Logout: (...args: any[]) => sessionMethods.Logout?.(...args),
      Refresh: (...args: any[]) => sessionMethods.Refresh?.(...args),
      GetStatus: () => sessionMethods.GetStatus?.() ?? "live",
      WaitForLoad: () => sessionMethods.WaitForLoad?.() ?? "live",
      GetSnapshot: () => sessionMethods.GetSnapshot?.() ?? ["live", this.currentView, this.currentView],
    });
    session.export(Gio.DBus.session, "/works/allegedly/Dashboard");
    service.export(Gio.DBus.session, this.path);
    this.acquireName();
    const unexportControl = exportTestControl("fake-control.xml", {
      ...controlMethods,
      SetView(view) {
        daemon.currentView = view;
        service.emit_signal("ViewChanged", new GLib.Variant("(s)", [view]));
      },
      SetViewSilently(view) {
        daemon.currentView = view;
      },
      ReleaseGetView() {
        const pending = daemon.pendingViews.shift();
        if (!pending) throw new Error("no GetView reply is pending");
        daemon.replies += 1;
        pending.invocation.return_value(new GLib.Variant("(s)", [pending.view]));
      },
      ReleaseName() {
        daemon.releaseName();
      },
      AcquireName() {
        daemon.acquireName();
      },
      GetCounters() {
        return [daemon.getCalls, daemon.replies, daemon.pendingViews.length];
      },
      Stop() {
        GLib.idle_add(GLib.PRIORITY_DEFAULT_IDLE, () => {
          daemon.releaseName();
          daemon.loop.quit();
          return GLib.SOURCE_REMOVE;
        });
      },
    });
    this.loop.run();
    session.unexport();
    unexportControl();
  }
}
