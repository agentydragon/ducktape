import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import path from "node:path";
import { replayMinifiedD3 } from "./d3_shape_minified.mjs";

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-min-"));
const operations = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "operations.json");
const { verdict, graph } = await replayMinifiedD3(output, operations);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.ok(graph.modules.size > 1, "entry did not load a split");
for (const name of ["line", "curveBasis", "arc", "pie", "symbol", "stack"]) {
  assert.equal(graph.api[name].name, name);
}
