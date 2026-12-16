import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { replay } from "../operations_ladder/replay.mjs";

function consume(api) {
  const values = [3, 7, 2, 9, 4];
  const bins = api.bin().domain([0, 10]).thresholds([5])(values);
  return {
    exports: Object.keys(api),
    sorted: Array.from(api.sort(values, api.descending)),
    buckets: Array.from(
      api.rollup(values.values(), api.sum, (n) => n % 2),
      ([key, total]) => [key, total]
    ),
    median: api.median(values),
    histogram: Array.from(bins, (bin) => [bin.x0, bin.x1, ...bin]),
    shared: Array.from(api.intersection(values, new Set([2, 9, 42]))),
  };
}

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-array-"));
const { verdict, graph } = await replay(
  output,
  "d3_array",
  readFileSync(process.argv[2], "utf8"),
  "4e24ca07df2a535953796a9b4e4b07c475b64c002048b984d3e933832dd6f5c8",
  consume,
  import.meta.dirname
);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.ok(graph.modules.size > 1, "entry did not load a split");
