import { register } from "./host.mjs";

export let live = false;
export function write(next) {
  live = next;
  return live;
}
function reader(next) {
  return write(flag === undefined && next);
}
const saved = register;
export var flag = undefined;
export const result = saved(reader);
export const seen = flag === undefined && live;
