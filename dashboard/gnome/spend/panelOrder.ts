import type * as Gio from "gi://Gio";

// Preserve saved positions across upgrades. Ignore retired items and append new ones in schema order.
export function panelOrder(settings: Gio.Settings): string[] {
  const items = settings.settings_schema.get_key("spend-panel-order").get_default_value().deepUnpack();
  const saved = settings.get_strv("spend-panel-order").filter((id) => items.includes(id));
  return [...new Set([...saved, ...items])];
}
