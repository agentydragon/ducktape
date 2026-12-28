// Minimal ambient declarations for the GJS and GNOME Shell modules this
// extension imports. There are no published types for resource:/// shell
// modules; keep these stubs to the surface actually used.

declare module "gi://Gio" {
  export namespace AppInfo {
    function launch_default_for_uri(uri: string, parent: unknown): boolean;
  }
  export namespace BusType {
    const SESSION: number;
  }
  export namespace DBusProxyFlags {
    const NONE: number;
  }
  export namespace DBusCallFlags {
    const NONE: number;
  }
  export namespace DBusConnectionFlags {
    const AUTHENTICATION_CLIENT: number;
    const MESSAGE_BUS_CONNECTION: number;
  }
  export class Cancellable {
    cancel(): void;
    is_cancelled(): boolean;
  }
  export class DBusProxy {
    static new_for_bus(
      busType: number,
      flags: number,
      info: unknown,
      name: string,
      objectPath: string,
      interfaceName: string,
      cancellable: Cancellable | null,
      callback: (source: unknown, result: unknown) => void
    ): void;
    static new_for_bus_finish(result: unknown): DBusProxy;
    static new(
      connection: DBusConnection,
      flags: number,
      info: unknown,
      name: string,
      objectPath: string,
      interfaceName: string,
      cancellable: Cancellable | null,
      callback: (proxy: unknown, result: unknown) => void
    ): void;
    static new_finish(result: unknown): DBusProxy;
    call(
      methodName: string,
      parameters: unknown,
      flags: number,
      timeoutMs: number,
      cancellable: Cancellable | null,
      callback: (proxy: DBusProxy, result: unknown) => void
    ): void;
    call_finish(result: unknown): unknown;
    readonly g_name_owner: string | null;
    get_cached_property(name: string): { deep_unpack(): unknown } | null;
  }
  export class DBusConnection {
    static new_for_address(
      address: string,
      flags: number,
      info: unknown,
      cancellable: Cancellable | null,
      callback: (source: unknown, result: unknown) => void
    ): void;
    static new_for_address_finish(result: unknown): DBusConnection;
    set_exit_on_close(setting: boolean): void;
    close(cancellable: Cancellable | null, callback: (source: unknown, result: unknown) => void): void;
  }
}

declare module "resource:///org/gnome/shell/ui/main.js" {
  export function notifyError(title: string, message: string): void;
}

declare module "resource:///org/gnome/shell/ui/popupMenu.js" {
  export class PopupMenuItem {
    visible: boolean;
    constructor(label: string);
    connect(signal: string, callback: () => void): number;
  }
  export interface Menu {
    addMenuItem(item: PopupMenuItem): void;
  }
}

declare function logError(error: unknown, message?: string): void;
