import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import path from "node:path";
import { replayD3Shape } from "./d3_shape.mjs";

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-min-"));
const { verdict, graph } = await replayD3Shape(output);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.ok(graph.modules.size > 1, "entry did not load a split");
