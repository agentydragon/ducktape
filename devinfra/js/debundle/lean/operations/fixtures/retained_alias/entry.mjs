import { begin, register, confirm } from "./host.mjs";

export const marker = true;
let live = false;
function setLive(next) {
  live = next;
}
function write(next) {
  setLive(next);
  if (next) throw "delivery";
  return next;
}
function receive(next) {
  return write(next);
}
begin();
const saved = register;
export const result = saved(receive);
export const seen = live;
confirm(receive);
export { live as current };
