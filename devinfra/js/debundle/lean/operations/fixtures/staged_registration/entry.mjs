import { register } from "./host.mjs";

export let live = false;
export function write(next) {
  live = next;
  return live;
}
function reader(next) {
  return write(next);
}
const saved = register;
var flag = undefined;
export const result = saved(reader);
export const seen = flag === undefined && live;
