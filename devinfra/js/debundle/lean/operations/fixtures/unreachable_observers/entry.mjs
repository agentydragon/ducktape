import { items, sidebar, tab } from "./tables.mjs";
import { describe } from "./later.mjs";

console.log(JSON.stringify(globalThis.registry));
console.log(describe(2), items.join(" "), sidebar.defaultTab === tab);
export { describe, items, sidebar };
