import { log } from "./log.mjs";
import { odd } from "./odd.mjs";
function even(n) {
  return n === 0 ? true : odd(n - 1);
}
function half(n) {
  return even(n) ? n / 2 : (n - 1) / 2;
}
log.push(["entry", half(9), even(4)].join(" "));
export { even, half };
