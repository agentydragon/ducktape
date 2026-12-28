// Minimal ambient declarations for the GJS and GNOME Shell modules this
// extension imports. There are no published types for resource:/// shell
// modules; keep these stubs to the surface actually used.

declare module "gi://Gio" {
  export function icon_new_for_string(iconString: string): unknown;
  export function file_get_contents(path: string): [boolean, Uint8Array];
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
  export const DBus: { session: { emit_signal(...args: unknown[]): void } };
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
    static wrapJSObject(xml: string, methods: Record<string, unknown>): DBusExportedObject;
    get_info(): { name: string };
    emit_signal(name: string, parameters: unknown): void;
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
        get_range(): { recursiveUnpack(): [unknown, string[]] };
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
  export function file_get_contents(path: string): [boolean, Uint8Array];
  export function getenv(name: string): string | null;
  export function markup_escape_text(text: string): string;
  export function idle_add(priority: number, callback: () => number): number;
  export const PRIORITY_DEFAULT_IDLE: number;
  export const PRIORITY_DEFAULT: number;
  export function timeout_add_seconds(priority: number, seconds: number, callback: () => number): number;
  export function source_remove(id: number): boolean;
  export class MainLoop {
    static new(context: unknown, is_running: boolean): { run(): void; quit(): void };
  }
  export const SOURCE_REMOVE: number;
  export const SOURCE_CONTINUE: number;
  export class Variant {
    constructor(format: string, value: unknown);
  }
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
      addMenuItem(item: unknown): void;
      removeAll(): void;
      box: { add_style_class_name(name: string): void; remove_style_class_name(name: string): void };
    };
    accessible_name: string;
    _init(...args: unknown[]): void;
    connect(signal: string, callback: (...args: unknown[]) => void): number;
    disconnect(id: number): void;
    destroy(): void;
    add_child(child: unknown): void;
    remove_child(child: unknown): void;
    get_theme_node(): { get_foreground_color(): { red: number; green: number; blue: number } };
  }
}

declare module "gi://GLib" {
  export function file_get_contents(path: string): [boolean, Uint8Array];
  export function getenv(name: string): string | null;
  export function markup_escape_text(text: string): string;
  export function markup_escape_text(text: string, length: number): string;
  export function idle_add(priority: number, callback: () => number): number;
  export const PRIORITY_DEFAULT_IDLE: number;
  export function getenv(name: string): string | null;
}

declare module "resource:///org/gnome/shell/extensions/extension.js" {
  export class Extension {
    readonly uuid: string;
    readonly path: string;
    getSettings(schemaId: string): Gio.Settings;
    openPreferences(): void;
    enable(): void;
    disable(): void;
  }
}

declare module "resource:///org/gnome/shell/ui/main.js" {
  export function notifyError(title: string, message: string): void;
  export const overview: {
    hide(): void;
    visible: boolean;
  };
  export const panel: {
    addToStatusArea(role: string, indicator: unknown, position?: number, box?: string): unknown;
    statusArea: {
      dateMenu: {
        hide(): void;
        show(): void;
      };
    };
  };
}

declare module "gi://St" {
  export class Widget {
    [key: string]: any;
    constructor(props?: any);
    add_child(child: unknown): void;
    remove_child(child: unknown): void;
    insert_child_at_index(child: unknown, index: number): void;
    get_children(): unknown[];
    get_parent(): unknown;
    connect(signal: string, callback: (...args: unknown[]) => void): number;
    disconnect(id: number): void;
    destroy(): void;
    hide(): void;
    show(): void;
    add_style_class_name(name: string): void;
    remove_style_class_name(name: string): void;
    has_style_class_name(name: string): boolean;
  }
  export class BoxLayout extends Widget {
    add_child(child: unknown): void;
  }
  export class Label extends Widget {
    text: string;
    label: string;
    clutter_text: { line_wrap: boolean; line_wrap_mode: unknown; ellipsize: number };
  }
  export class Icon extends Widget {
    icon_name: string;
    gicon: unknown;
  }
  export class DrawingArea extends Widget {
    connect(signal: string, callback: (area: DrawingArea) => void): number;
  }
  export class GenericAccessible {
    static new_for_actor(actor: unknown): GenericAccessible;
    connect(signal: string, callback: (...args: unknown[]) => void): number;
    disconnect(id: number): void;
    add_state(state: number): void;
    remove_state(state: number): void;
  }
}

declare module "gi://Clutter" {
  export namespace PickMode {
    const REACTIVE: number;
    const INVISIBLE: number;
  }
  export namespace ActorAlign {
    const START: number;
    const CENTER: number;
    const END: number;
  }
  export namespace Orientation {
    const HORIZONTAL: number;
    const VERTICAL: number;
  }
  export const PRIORITY_DEFAULT: number;
}

declare module "gi://Pango" {
  export namespace WrapMode {
    const WORD_CHAR: number;
    const WORD: number;
  }
}

declare module "gi://Atk" {
  export function role_get_name(role: number): string;
  export namespace Role {
    const FILLER: number;
    const LEVEL_BAR: number;
  }
  export namespace StateType {
    const EXPANDED: number;
    const COLLAPSED: number;
    const FOCUSABLE: number;
    const EXPANDABLE: number;
  }
}

declare module "resource:///org/gnome/shell/ui/popupMenu.js" {
  export class PopupMenuItem {
    visible: boolean;
    label: {
      text: string;
      clutter_text: { line_wrap: boolean; line_wrap_mode: unknown; ellipsize: number };
      add_style_class_name(name: string): void;
      remove_style_class_name(name: string): void;
      set_markup(markup: string): void;
      get_text(): string;
      set_text(text: string): void;
      x_expand: boolean;
    };
    constructor(label: string, opts?: { reactive?: boolean; can_focus?: boolean });
    connect(signal: string, callback: (...args: unknown[]) => void): number;
    addMenuItem(item: unknown): void;
    add_style_class_name(name: string): void;
    set_sensitive(sensitive: boolean): void;
    setSensitive(sensitive: boolean): void;
    _field: any;
    accessible_name: string;
    insert_child_below(child: unknown, sibling: unknown): void;
    set_accessible_state(state: number, enabled: boolean): void;
    add_accessible_state(state: number): void;
    remove_accessible_state(state: number): void;
    hide(): void;
    show(): void;
    activate(): void;
  }
  export class PopupBaseMenuItem extends PopupMenuItem {
    constructor(props?: { reactive?: boolean; can_focus?: boolean });
    _box: any;
    _summaryLabel: any;
    _grantLabel: any;
    _amount: any;
    _context: any;
    _detailRows: any;
    _usageLabel: any;
    _resetLabel: any;
    _forecastLabel: any;
    _heading: any;
    label_actor: unknown;
    add_child(child: unknown): void;
    replace_child(oldChild: unknown, newChild: unknown): void;
    get_children(): any[];
  }
  export class PopupSeparatorMenuItem extends PopupBaseMenuItem {
    constructor(label?: string);
  }
  export class PopupSubMenuMenuItem extends PopupBaseMenuItem {
    constructor(label?: string, props?: { reactive?: boolean; can_focus?: boolean });
    menu: { addMenuItem(item: unknown): void; removeAll(): void; box: { add_style_class_name(name: string): void } };
  }
  export interface Menu {
    addMenuItem(item: unknown): void;
    removeAll(): void;
    box: { add_style_class_name(name: string): void };
    connect(signal: string, callback: (...args: unknown[]) => void): number;
  }
}

declare const global: {
  stage: {
    get_actor_at_pos(x: number, y: number, pick_mode: number): unknown;
    connect(signal: string, callback: () => void): number;
    disconnect(id: number): void;
    queue_redraw(): void;
  };
};

declare module "gi://Adw" {
  export class PreferencesPage {
    constructor(props?: { title?: string; icon_name?: string });
    add(child: unknown): void;
  }
  export class PreferencesGroup {
    constructor(props?: { title?: string; description?: string });
    add(child: unknown): void;
    remove(child: unknown): void;
    sensitive: boolean;
  }
  export class SwitchRow {
    constructor(props?: { title?: string; subtitle?: string });
  }
  export class ActionRow {
    constructor(props?: { title?: string; subtitle?: string });
    sensitive: boolean;
    add_suffix(child: unknown): void;
  }
  export class ComboRow {
    selected: number;
    constructor(props?: { title?: string; subtitle?: string; model?: unknown });
    connect(signal: string, callback: (...args: unknown[]) => void): number;
  }
}

declare module "gi://Gtk" {
  export namespace Align {
    const CENTER: number;
  }
  export class StringList {
    static new(items: string[]): StringList;
  }
  export class Switch {
    active: boolean;
    constructor(props?: { active?: boolean; valign?: number });
    connect(signal: string, callback: (...args: unknown[]) => void): number;
  }
  export class Button {
    sensitive: boolean;
    constructor(props?: { label?: string; icon_name?: string; tooltip_text?: string | number; valign?: number });
    connect(signal: string, callback: (...args: unknown[]) => void): number;
  }
  export class ColorDialog {
    constructor(props?: { title?: string; with_alpha?: boolean });
  }
  export class ColorDialogButton {
    rgba: { red: number; green: number; blue: number };
    constructor(props?: { dialog?: unknown; valign?: number });
    connect(signal: string, callback: (...args: unknown[]) => void): number;
  }
}

declare module "gi://Gdk" {
  export class RGBA {
    red: number;
    green: number;
    blue: number;
    parse(value: string): boolean;
  }
}

declare module "resource:///org/gnome/Shell/Extensions/js/extensions/prefs.js" {
  export class ExtensionPreferences {
    getSettings(schemaId: string): Gio.Settings;
    fillPreferencesWindow(window: {
      set_default_size(width: number, height: number): void;
      add(page: unknown): void;
      connect(signal: string, callback: () => void): number;
    }): void;
  }
}
