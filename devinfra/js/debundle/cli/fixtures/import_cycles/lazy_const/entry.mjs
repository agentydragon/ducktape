import { log } from "./log.mjs";
const describe = () => `${label}: ${count()}`;
const label = "items";
function count() {
  return 3;
}
log.push(describe());
export { describe, label, count };
