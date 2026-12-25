import { parseArgs } from "node:util";
import { inventory } from "./test262_conformance.mjs";

const { values } = parseArgs({
  options: { results: { type: "string" }, suite: { type: "string" }, prefix: { type: "string", default: "" } },
});
const rows = inventory(values.suite, values.results).filter(({ id }) => id.startsWith(values.prefix));
console.log(JSON.stringify(rows, null, 2));
