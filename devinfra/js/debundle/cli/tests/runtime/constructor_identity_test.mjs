import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { movedReadingEntry, certify, refuseFirstOperation, stageMove } from "../../check_move.mjs";
import * as original from "../../fixtures/constructor_identity/entry.mjs";

const source = readFileSync(new URL("../../fixtures/constructor_identity/entry.mjs", import.meta.url), "utf8");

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
  const target = "constructors.mjs";
  const { entry, operation, out } = stageMove(source, [0, 1, 2], {
    target: target,
    importOrder: [],
    imports: { "entry.mjs": [target] },
  });
  certify(entry, operation, out);
  const api = await import(path.join(out, "entry.mjs"));
  const { Point, Span } = await import(path.join(out, target));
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

test("the prototype write cannot move before the constructor initializer", async () => {
  const { entry, operation, out } = stageMove(source, [1], movedReadingEntry);
  const verdict = refuseFirstOperation([entry, operation, out]);
  assert.match(verdict.reason, /cannot exchange units 0 and 1/);

  // var Point exists but is still undefined when the assignment runs.
  const write = source.indexOf("Point.prototype.shift");
  const next = source.indexOf("var Span");
  assert(write > 0 && next > write);
  const early = path.join(path.dirname(entry), "early.mjs");
  writeFileSync(early, source.slice(write, next) + source.slice(0, write) + source.slice(next));
  await assert.rejects(import(early), { name: "TypeError", message: /prototype/ });
});
