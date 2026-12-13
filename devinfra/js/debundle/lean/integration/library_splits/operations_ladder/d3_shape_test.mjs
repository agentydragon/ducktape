import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { replayD3Shape } from "./d3_shape.mjs";

test("run the full d3-shape split", async () => {
  const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-shape-"));
  const { verdict } = await replayD3Shape(output);
  assert.equal(verdict.status, "accepted", verdict.reason);
});

test("run d3-shape with source-map derived moves", async () => {
  const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-mapped-"));
  const { verdict } = await replayD3Shape(output, true);
  assert.equal(verdict.status, "accepted", verdict.reason);
});
