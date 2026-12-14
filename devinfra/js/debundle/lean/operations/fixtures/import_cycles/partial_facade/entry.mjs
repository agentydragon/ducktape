import { log } from "./log.mjs";
function read() {
  return value;
}
try {
  read();
} catch (error) {
  log.push(error.name);
}
let value = 1;
function bump() {
  value += 1;
}
log.push(["retained", read()].join(" "));
export { bump, read, read as readAlias };
