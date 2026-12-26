import { metadata } from "./leaks-metadata.mjs";

export async function load() {
  const url = new URL("./child.mjs", import.meta.url);
  const child = await import("./child.mjs");
  return [url.href, child.value];
}

export function resolve(specifier) {
  return import.meta.resolve ? import.meta.resolve(specifier) : specifier;
}

export { metadata };
