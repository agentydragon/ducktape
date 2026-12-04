import { greeting } from "./shared.mjs";

export let counter = 0;
export function bump() {
  counter += 1;
  return counter;
}
export const table = { size: 3 };
export const load = () => import("./lazy.mjs");
export async function describe(suffix) {
  const lazy = await import("./lazy.mjs");
  return lazy.label(suffix);
}
export const loadNamed = (request) => import(request);
export const here = import.meta.url.split("/").pop();
export const limit = 9;
console.log("entry", greeting, table.size, here, limit);
