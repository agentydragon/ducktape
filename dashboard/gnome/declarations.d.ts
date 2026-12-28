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
  export namespace BusNameOwnerFlags {
    const NONE: number;
  }
  export const DBus: { session: unknown };
  export function bus_own_name(
    busType: number,
    name: string,
    flags: number,
    acquireCallback: unknown,
    nameAcquiredCallback: unknown,
    nameLostCallback: unknown
  ): number;
  export function bus_unown_name(ownerId: number): void;
  export class File {
    static new_for_uri(uri: string): File;
    get_parent(): File;
    get_child(name: string): File;
    load_contents(cancellable: unknown): [boolean, Uint8Array];
  }
  export class DBusNodeInfo {
    static new_for_xml(xml: string): { interfaces: { name: string }[] };
  }
  export class DBusExportedObject {
    static wrapJSObject(xml: string, methods: Record<string, (...args: never[]) => unknown>): DBusExportedObject;
    get_info(): { name: string };
    export(connection: unknown, path: string): void;
    unexport(): void;
  }
  export class Cancellable {
    cancel(): void;
    is_cancelled(): boolean;
  }
  export class DBusProxy {
    static new_for_bus(busType: number, ...args: unknown[]): void;
    static new_for_bus_finish(result: unknown): DBusProxy;
    static new(connection: DBusConnection, ...args: unknown[]): void;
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
    connect(signal: string, callback: (...args: unknown[]) => void): number;
    disconnect(id: number): void;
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
    connect(signal: string, callback: () => void): number;
    close(cancellable: unknown, callback: unknown): void;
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

declare class TextDecoder {
  constructor(encoding?: string);
  decode(data: Uint8Array): string;
}

interface ImportMeta {
  readonly url: string;
}
declare module "gi://Gio" {
  export class Settings {
    connect(signal: string, callback: (...args: unknown[]) => void): number;
    disconnect(id: number): void;
    get_string(key: string): string;
    get_boolean(key: string): boolean;
    get_strv(key: string): string[];
    set_string(key: string, value: string): boolean;
    set_strv(key: string, value: string[]): boolean;
    set_boolean(key: string, value: boolean): boolean;
    bind(key: string, object: unknown, property: string, flags: number): void;
    reset(key: string): void;
    readonly settings_schema: {
      get_key(name: string): {
        get_range(): [unknown, [string, ...string[]]];
        get_default_value(): { deepUnpack(): string[] };
      };
    };
  }
  export namespace SettingsBindFlags {
    const DEFAULT: number;
    const GET: number;
  }
}

declare module "gi://GLib" {
  export const PRIORITY_DEFAULT: number;
  export function timeout_add_seconds(priority: number, seconds: number, callback: () => number): number;
  export function source_remove(id: number): boolean;
  export const SOURCE_REMOVE: number;
  export const SOURCE_CONTINUE: number;
}

declare module "gi://GObject" {
  export function registerClass<T>(cls: T): T;
}

declare module "resource:///org/gnome/shell/ui/panelMenu.js" {
  export class Button {
    menu: {
      connect(signal: string, callback: (...args: unknown[]) => void): number;
      disconnect(id: number): void;
      isOpen: boolean;
    };
    _init(...args: unknown[]): void;
    connect(signal: string, callback: (...args: unknown[]) => void): number;
    disconnect(id: number): void;
    destroy(): void;
  }
}
