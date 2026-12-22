import { h as x, readable as other } from "./provider.mjs";
import { q as y } from "./other.mjs";
const readable = 100;
const result = x() + other() + y();
function call(readable) {
  return x() + readable;
}
export { x, y, other, readable, result, call };
