import { items, sidebar } from "./tables.mjs";

function describe(depth) {
  return depth > 0 ? count(depth - 1) : sidebar.name + "/" + sidebar.defaultTab;
}
function count(depth) {
  return describe(depth) + ":" + items.length;
}
export { describe };
