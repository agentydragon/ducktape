// Replay upstream-file recovery on the full package entries.
import { mkdirSync } from "node:fs";
import path from "node:path";
import { replayD3Shape } from "./d3_shape.mjs";
import { replayMinifiedD3 } from "./d3_shape_minified.mjs";
import { replaySemver } from "./semver.mjs";

const cases = new Map([
  ["semver", replaySemver],
  ["d3-shape", replayD3Shape],
  ["d3-shape-minified", replayMinifiedD3],
]);
const [output, selection, extra] = process.argv.slice(2);
if (!output || !path.isAbsolute(output) || (selection !== undefined && !cases.has(selection)) || extra !== undefined) {
  throw new Error(`usage: operations_ladder ABSOLUTE_OUTPUT [${[...cases.keys()].join("|")}]`);
}
mkdirSync(output);

for (const [name, run] of cases) {
  if (selection !== undefined && selection !== name) continue;
  // The two D3 builds each stage a bundle.mjs and their upstream sources.
  const dir = !selection && name === "d3-shape-minified" ? path.join(output, name) : output;
  if (dir !== output) mkdirSync(dir);
  const { verdict } = await run(dir);
  console.log(name, verdict);
  if (verdict.status === "rejected") process.exitCode = 1;
}
