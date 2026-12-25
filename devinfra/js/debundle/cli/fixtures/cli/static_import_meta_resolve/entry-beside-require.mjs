export async function load() {
  const url = new URL("./child.mjs", import.meta.url);
  const child = await import("./child.mjs");
  return [url.href, child.value];
}
export function addon() {
  return import.meta.require("/addon.node");
}
