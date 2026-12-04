// Replay upstream-file recovery on the full package entries.
import assert from "node:assert/strict";
import { mkdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { replayD3Shape } from "./d3_shape.mjs";
import { replay } from "./replay.mjs";
import { replaySemver } from "./semver.mjs";

function replayAcorn(output) {
  const parser = readFileSync(fileURLToPath(import.meta.resolve("acorn")), "utf8");
  return replay(output, "acorn", parser, "76254fc76529713b4dfd2532972d17a991ffd9aafeebb1f977445b5506b9fb0b", (api) => {
    // U+1D7CE is valid in the continuation of an identifier.
    const binding = api.parse("let a𝟎 = 1", { ecmaVersion: 2022 }).body[0].declarations[0].id.name;
    assert.equal(binding, "a𝟎");
    return Object.keys(api);
  });
}

const cases = new Map([
  ["acorn", replayAcorn],
  ["semver", replaySemver],
  ["d3-shape", replayD3Shape],
]);
const [output, selection, extra] = process.argv.slice(2);
if (!output || !path.isAbsolute(output) || (selection !== undefined && !cases.has(selection)) || extra !== undefined) {
  throw new Error(`usage: operations_ladder ABSOLUTE_OUTPUT [${[...cases.keys()].join("|")}]`);
}
mkdirSync(output);

for (const [name, run] of cases) {
  if (selection !== undefined && selection !== name) continue;
  const { verdict } = await run(output);
  console.log(name, verdict);
  if (verdict.status === "rejected") process.exitCode = 1;
}
