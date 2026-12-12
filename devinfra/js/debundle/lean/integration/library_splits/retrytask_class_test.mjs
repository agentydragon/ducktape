import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { parseModule } from "../../native_js/parse_module.mjs";

const input = path.resolve(process.argv[2], "dist/retrier.js");
const inputBytes = readFileSync(input);
assert.equal(
  createHash("sha256").update(inputBytes).digest("hex"),
  "86a1ccc63d7cce261886d404d4e3aa38dd40bbf802d9c3e9340ca047e5e86e66"
);
const text = inputBytes.toString("utf8");
const root = process.env.TEST_TMPDIR;
const original = parseModule(input).body[7];
assert.equal(original.type, "ClassDeclaration");
assert.equal(original.id.name, "RetryTask");
const exactClass = text.slice(original.start, original.end);
const project = (name, cls) => {
  const file = path.join(root, name + ".mjs");
  writeFileSync(file, cls + "\nexport { RetryTask };\n");
  return file;
};
const projection = project("projected", exactClass);
const draw = "Math.random().toString(36).slice(2)";
const altered = (from, to) => {
  const mutant = exactClass.replace(from, to);
  assert.notEqual(mutant, exactClass);
  return mutant;
};
const eager = project("eager", altered("id = " + draw, "static id = " + draw));
async function trace(url) {
  const events = [];
  const originalMath = globalThis.Math;
  const originalDate = globalThis.Date;
  const draws = [0.5, 0.75];
  let cursor = 0;
  const math = {
    get random() {
      events.push("random lookup");
      return function () {
        assert.equal(this, math);
        events.push("draw");
        return draws[cursor++];
      };
    },
  };
  globalThis.Math = math;
  globalThis.Date = { now: () => 23 };
  try {
    const cls = (await import(pathToFileURL(url).href)).RetryTask;
    const creation = events.slice();
    const first = new cls(null, null, null, null);
    const afterFirst = events.slice();
    const second = new cls(null, null, null, null);
    return {
      creation,
      afterFirst,
      events,
      ids: [first.id, second.id],
      timestamps: [first.timestamp, second.timestamp],
    };
  } finally {
    globalThis.Math = originalMath;
    globalThis.Date = originalDate;
  }
}
const expected = {
  creation: [],
  afterFirst: ["random lookup", "draw"],
  events: ["random lookup", "draw", "random lookup", "draw"],
  ids: ["i", "r"],
  timestamps: [23, 23],
};
assert.deepEqual(await trace(projection), expected);
assert.deepEqual((await trace(eager)).creation, ["random lookup", "draw"]);
assert.deepEqual(readFileSync(input), inputBytes);
