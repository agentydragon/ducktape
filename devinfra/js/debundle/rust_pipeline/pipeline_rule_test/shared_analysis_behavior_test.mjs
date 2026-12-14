import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

for (const [tree, modules] of [
  [process.env.OUTPUT_A, ["values.js"]],
  [process.env.OUTPUT_B, ["input.js", "double.js"]],
]) {
  const chunk = path.join(tree, "app/main");
  const files = readdirSync(chunk).filter((file) => file.endsWith(".js"));
  assert.deepEqual(files.sort(), [...modules, "entry.js"].sort());
  assert(!existsSync(path.join(tree, "GATE_REJECTED")));
  const report = path.join(tree, "reports/tree/main/translation_validation.json");
  const validation = JSON.parse(readFileSync(report, "utf8"));
  assert(validation.gate_accepts);
  assert(validation.accepts);

  const { input, double } = await import(pathToFileURL(path.join(chunk, "entry.js")));
  assert.equal(input, 2);
  assert.equal(double, 4);
}
