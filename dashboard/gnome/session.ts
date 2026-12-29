import Gio from "gi://Gio";

const SESSION_NAME = "works.allegedly.Dashboard";
const SESSION_PATH = "/works/allegedly/Dashboard";
const SESSION_INTERFACE = "works.allegedly.Dashboard.Session1";

export class DashboardSession {
  private _busAddress: string | null;
  private _connection: Gio.DBusConnection | null = null;
  private _proxy: Gio.DBusProxy | null = null;
  private _pendingCalls: string[] = [];
  private _cancellable = new Gio.Cancellable();

  constructor(busAddress: string | null = null) {
    this._busAddress = busAddress;
    this._connect();
  }

  private _connect(): void {
    if (!this._busAddress) {
      Gio.DBusProxy.new_for_bus(
        Gio.BusType.SESSION,
        Gio.DBusProxyFlags.NONE,
        null,
        SESSION_NAME,
        SESSION_PATH,
        SESSION_INTERFACE,
        this._cancellable,
        (_source: unknown, result: unknown) => {
          try {
            this._attach(Gio.DBusProxy.new_for_bus_finish(result));
          } catch (error) {
            if (!this._cancellable.is_cancelled())
              logError(error, "Could not connect to the Dashboard session service");
          }
        }
      );
      return;
    }

    Gio.DBusConnection.new_for_address(
      this._busAddress,
      Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
      null,
      this._cancellable,
      (_source, result) => {
        try {
          const connection = Gio.DBusConnection.new_for_address_finish(result);
          connection.set_exit_on_close(false);
          this._connection = connection;
          Gio.DBusProxy.new(
            connection,
            Gio.DBusProxyFlags.NONE,
            null,
            SESSION_NAME,
            SESSION_PATH,
            SESSION_INTERFACE,
            this._cancellable,
            (_proxy: unknown, proxyResult: unknown) => {
              try {
                this._attach(Gio.DBusProxy.new_finish(proxyResult));
              } catch (error) {
                if (!this._cancellable.is_cancelled())
                  logError(error, "Could not connect to the Dashboard session service");
              }
            }
          );
        } catch (error) {
          if (!this._cancellable.is_cancelled()) logError(error, "Could not connect to the Dashboard session bus");
        }
      }
    );
  }

  private _attach(proxy: Gio.DBusProxy): void {
    if (this._cancellable.is_cancelled()) return;
    this._proxy = proxy;
    for (const method of this._pendingCalls.splice(0)) this._call(method);
  }

  call(method: string): void {
    if (this._cancellable.is_cancelled()) return;
    if (!this._proxy) {
      this._pendingCalls.push(method);
      return;
    }
    this._call(method);
  }

  private _call(method: string): void {
    const proxy = this._proxy;
    if (!proxy) return;
    proxy.call(method, null, Gio.DBusCallFlags.NONE, -1, this._cancellable, (proxy, result) => {
      try {
        proxy.call_finish(result);
      } catch (error) {
        if (!this._cancellable.is_cancelled()) logError(error, `Dashboard session ${method} failed`);
      }
    });
  }

  destroy(): void {
    this._cancellable.cancel();
    this._pendingCalls = [];
    this._connection?.close(null, null);
    this._connection = null;
    this._proxy = null;
  }
}
