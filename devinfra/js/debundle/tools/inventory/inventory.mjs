import { readFileSync } from "node:fs";
import { basename } from "node:path";
import { parseArgs } from "node:util";
import { inventory } from "./index.mjs";

const { values, positionals } = parseArgs({
  allowPositionals: true,
  options: { verdict: { type: "string" }, source: { type: "string" }, help: { type: "boolean" } },
});
const usage = "usage: inventory ENTRY.mjs [--verdict VERDICT.json] [--source PATH_IN_VERDICT]";
if (values.help) {
  console.log(usage);
} else {
  if (positionals.length !== 1) throw new Error(usage);
  const [entry] = positionals;
  // Preserve the BOM in source coordinates and reject lossy UTF-8 decoding.
  const code = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(readFileSync(entry));
  const verdict = values.verdict === undefined ? undefined : JSON.parse(readFileSync(values.verdict, "utf8"));
  console.log(JSON.stringify(inventory(code, values.source ?? basename(entry), verdict)));
}
