import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { checkMove, stageMove } from "./check_move.mjs";
import * as original from "./fixtures/constructor_identity/entry.mjs";

const source = readFileSync(new URL("./fixtures/constructor_identity/entry.mjs", import.meta.url), "utf8");

function observe(api) {
  const start = api.point(3);
  const shifted = start.shift(4);
  assert.notEqual(shifted, start);
  assert.equal(Object.getPrototypeOf(shifted), Object.getPrototypeOf(start));
  const { span } = api.mark(start, "first");
  assert.equal(span.start, start);
  const peer = api.mark(start, "second").span;
  assert.notEqual(span.range, peer.range);
  span.range[1] = shifted.x;
  assert.deepEqual(peer.range, [3, 0]);
  assert.deepEqual(api.mark(start), {});
  return [span.source, peer.source, span.range];
}

test("retained factories use the moved constructors and their installed prototype", async () => {
  const { entry, operation, out } = stageMove(source, [0, 1, 2]);
  const run = spawnSync(process.env.OPERATIONS, [entry, operation, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).certificateStartup.candidateCertifiedNormal, true);
  const api = await import(path.join(out, "entry.mjs"));
  const { Point, Span } = await import(path.join(out, "worker.mjs"));
  assert.deepEqual(Object.keys(api), Object.keys(original));
  const expected = observe(original);
  assert.deepEqual(expected, ["first", "second", [3, 7]]);
  assert.deepEqual(observe(api), expected);
  // A copy with identical fields would pass the value checks above.
  const start = api.point(3);
  assert.ok(start instanceof Point);
  assert.ok(start.shift(4) instanceof Point);
  assert.ok(api.mark(start, "first").span instanceof Span);
});

test("the prototype write cannot move before the constructor initializer", () => {
  const verdict = checkMove(source, [1], 1);
  assert.match(verdict.reason, /cannot exchange units 0 and 1/);
});
