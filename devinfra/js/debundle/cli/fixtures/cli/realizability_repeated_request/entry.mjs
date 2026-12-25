import fallback from "./dep.mjs";
import { named } from "./dep.mjs";
const label = "label";
function describe() {
  return [label, fallback, named].join(":");
}
export { describe };
