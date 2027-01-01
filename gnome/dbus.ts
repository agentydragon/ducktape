import Gio from "gi://Gio";

const interfaces = Gio.File.new_for_uri(import.meta.url)
  .get_parent()
  .get_child("dbus");

export function loadInterfaceXml(filename: string): string {
  const [, bytes] = interfaces.get_child(filename).load_contents(null);
  return new TextDecoder().decode(bytes);
}

// Test controls use their XML interface name as the bus name and its components as the object path.
// Each `shared` entry is `{filename, methods}`: another interface exported on the same object path,
// without owning a bus name of its own.
export function exportTestControl(
  filename: string,
  methods: Record<string, (...args: never[]) => unknown>,
  shared: { filename: string; methods: Record<string, (...args: never[]) => unknown> }[] = []
): () => void {
  const control = Gio.DBusExportedObject.wrapJSObject(loadInterfaceXml(filename), methods);
  const name = control.get_info().name;
  const path = "/" + name.replaceAll(".", "/");
  const controls = [
    control,
    ...shared.map((entry) => Gio.DBusExportedObject.wrapJSObject(loadInterfaceXml(entry.filename), entry.methods)),
  ];
  for (const exported of controls) exported.export(Gio.DBus.session, path);
  const owner = Gio.bus_own_name(Gio.BusType.SESSION, name, Gio.BusNameOwnerFlags.NONE, null, null, null);
  return () => {
    Gio.bus_unown_name(owner);
    for (const exported of controls) exported.unexport();
  };
}

// A getter has one outstanding call. A newer read, a ViewChanged signal, or an
// owner change can supersede it before Gio delivers either its value or its error.
export class DBusGetter {
  method: string;
  timeoutMs: number;
  private _pending: Gio.Cancellable | null = null;

  constructor(method: string, timeoutMs = -1) {
    this.method = method;
    this.timeoutMs = timeoutMs;
    this._pending = null;
  }

  cancel(): void {
    const pending = this._pending;
    this._pending = null;
    pending?.cancel();
  }

  read(proxy: Gio.DBusProxy | null, onValue: (value: unknown) => void, onError: (error: unknown) => void): void {
    this.cancel();
    const owner = proxy?.g_name_owner;
    if (!owner) return;
    const pending = new Gio.Cancellable();
    this._pending = pending;
    proxy.call(this.method, null, Gio.DBusCallFlags.NONE, this.timeoutMs, pending, (source, result) => {
      const current = this._pending === pending && owner === source.g_name_owner;
      if (this._pending === pending) this._pending = null;
      try {
        const reply = source.call_finish(result) as { deep_unpack(): unknown[] };
        if (current) onValue(reply.deep_unpack()[0]);
      } catch (error) {
        if (current) onError(error);
      }
    });
  }
}

export class ViewDaemon {
  name: string;
  private _path: string;
  private _interface: { name: string };
  private _busAddress: string | null;
  private _connection: Gio.DBusConnection | null = null;
  viewGetter: DBusGetter;
  private _onView: (rawView: string) => void;
  private _onProperties: (proxy: Gio.DBusProxy, lastAttemptAt: number, nextRetryAt: number) => void;
  private _onOwnerChanged: (proxy: Gio.DBusProxy) => void;
  private _onConnectError: (error: unknown) => void;
  private _onReadError: (error: unknown) => void;
  proxy: Gio.DBusProxy | null = null;
  private _connecting = false;
  cancellable: Gio.Cancellable;
  private _handlers: number[] = [];
  constructor(opts: {
    name: string;
    path: string;
    interfaceFile: string;
    busAddress: string | null;
    timeoutMs?: number;
    onView: (rawView: string) => void;
    onProperties: (proxy: Gio.DBusProxy, lastAttemptAt: number, nextRetryAt: number) => void;
    onOwnerChanged: (proxy: Gio.DBusProxy) => void;
    onConnectError: (error: unknown) => void;
    onReadError: (error: unknown) => void;
  }) {
    const {
      name,
      path,
      interfaceFile,
      busAddress,
      timeoutMs,
      onView,
      onProperties,
      onOwnerChanged,
      onConnectError,
      onReadError,
    } = opts;
    this.name = name;
    this._path = path;
    this._interface = Gio.DBusNodeInfo.new_for_xml(loadInterfaceXml(interfaceFile)).interfaces[0];
    this._busAddress = busAddress;
    this._connection = null;
    // The indicator decides when an incoming view is valid enough to supersede a pending read.
    this.viewGetter = new DBusGetter("GetView", timeoutMs);
    this._onView = onView;
    this._onProperties = onProperties;
    this._onOwnerChanged = onOwnerChanged;
    this._onConnectError = onConnectError;
    this._onReadError = onReadError;
    this.proxy = null;
    this._connecting = false;
    this.cancellable = new Gio.Cancellable();
    this._handlers = [];
  }

  connect(): void {
    if (this.proxy || this._connecting || this.cancellable.is_cancelled()) return;
    if (!this._busAddress) {
      this._connectProxy(null);
      return;
    }
    this._connecting = true;
    Gio.DBusConnection.new_for_address(
      this._busAddress,
      Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
      null,
      this.cancellable,
      (_source: unknown, result: unknown) => {
        this._connecting = false;
        try {
          const connection = Gio.DBusConnection.new_for_address_finish(result);
          connection.set_exit_on_close(false);
          if (this.cancellable.is_cancelled()) {
            connection.close(null, null);
            return;
          }
          this._connection = connection;
          connection.connect("closed", () => {
            if (!this.cancellable.is_cancelled()) this._onConnectError(new Error("Host session bus disconnected"));
          });
          this._connectProxy(connection);
        } catch (error) {
          if (!this.cancellable.is_cancelled()) this._onConnectError(error);
        }
      }
    );
  }

  private _connectProxy(connection: Gio.DBusConnection | null): void {
    this._connecting = true;
    const args = [
      Gio.DBusProxyFlags.NONE,
      this._interface,
      this.name,
      this._path,
      this._interface.name,
      this.cancellable,
      (_source: unknown, result: unknown) => {
        this._connecting = false;
        try {
          const proxy = connection ? Gio.DBusProxy.new_finish(result) : Gio.DBusProxy.new_for_bus_finish(result);
          if (!this.cancellable.is_cancelled()) this._attach(proxy);
        } catch (error) {
          if (!this.cancellable.is_cancelled()) this._onConnectError(error);
        }
      },
    ];
    if (connection) Gio.DBusProxy.new(connection, ...args);
    else Gio.DBusProxy.new_for_bus(Gio.BusType.SESSION, ...args);
  }

  private _attach(proxy: Gio.DBusProxy): void {
    this.proxy = proxy;
    this._handlers.push(
      proxy.connect("g-signal", (_proxy, sender, name, parameters) => {
        if (name !== "ViewChanged" || sender !== proxy.g_name_owner) return;
        this._onView((parameters as { deep_unpack(): unknown[] }).deep_unpack()[0] as string);
      })
    );
    this._handlers.push(proxy.connect("g-properties-changed", () => this._readProperties()));
    this._handlers.push(
      proxy.connect("notify::g-name-owner", () => {
        this.viewGetter.cancel();
        this._onOwnerChanged(proxy);
        this._sync();
      })
    );
    this._sync();
  }

  private _sync(): void {
    if (!this.proxy) return;
    this._readProperties();
    if (this.proxy.g_name_owner) this.fetchView();
  }

  private _readProperties(): void {
    if (!this.proxy) return;
    const proxy = this.proxy;
    const timestamp = (name: string): number => {
      if (!proxy.g_name_owner) return 0;
      const value = proxy.get_cached_property(name)?.deep_unpack();
      return typeof value === "number" && Number.isFinite(value) ? value : 0;
    };
    this._onProperties(proxy, timestamp("LastAttemptAt"), timestamp("NextRetryAt"));
  }

  fetchView(): void {
    this.viewGetter.read(this.proxy, (value) => this._onView(value as string), this._onReadError);
  }

  destroy(): void {
    this.cancellable.cancel();
    this.viewGetter.cancel();
    for (const id of this._handlers) this.proxy?.disconnect(id);
    this._handlers = [];
    this.proxy = null;
    this._connection?.close(null, null);
    this._connection = null;
  }
}
