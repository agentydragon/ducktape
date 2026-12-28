// Type-only shim for the flattened import in the importing module:
// the shipped zip flattens every module to the root, so runtime code
// imports "./dbu.js"; tsc resolves that
// relative to this file, so re-export from the real package path.
export { loadInterfaceXml, exportTestControl, DBusGetter, ViewDaemon } from "../../gnome/dbus.js";
