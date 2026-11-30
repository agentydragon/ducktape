import { bump, counter, table } from "./entry.mjs";

console.log("lazy", counter);
export function label(suffix) {
  return `${table.size}:${counter}:${suffix}`;
}
export const view = () => ({ bump, counter, table });
