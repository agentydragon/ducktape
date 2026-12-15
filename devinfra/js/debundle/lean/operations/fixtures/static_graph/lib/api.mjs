function advance() {
  tick();
}
function tick() {
  step();
}
import "../before.mjs";
import { advance as step, current } from "./provider.mjs";

export { advance, current };
