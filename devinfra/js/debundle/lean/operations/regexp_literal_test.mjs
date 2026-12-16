import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { certifyMove, stageMove, strictRefusal } from "./check_move.mjs";

const flags = ["--host-promise", "ecmascript"];

for (const [input, pattern, replacement] of [
  ["circle", /circle/g, "ring"],
  ["blue", /blue/, "green"],
  ["xx", /x/, "[$&]"],
  ["blueblue", /blue/, "blue!"],
  ["aaaaa", /aa/g, "X"],
  ["aaaab", /aaab/g, "$$:$&"],
  ["a.b/aXb/a.b", /a\.b/g, "[$&]"],
  ["a|b/a|b/", /a\|b\//g, ""],
  ["\ud800ab😀ab", /ab/g, "\udc00$&"],
  ["not here", /absent/g, "$$"],
  ["", /absent/, "x"],
  ["ab".repeat(512), /ab/g, "ab!"],
]) {
  test("fixed replacement: " + pattern, () => {
    const expected = input.replace(pattern, replacement);
    const source = `
      const re = ${pattern};
      export const value = ${JSON.stringify(input)}.replace(re, ${JSON.stringify(replacement)});
      if (value !== ${JSON.stringify(expected)} || re.lastIndex !== 0) throw 1;
    `;
    const { entry, operation, out } = stageMove(source, [0]);
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { value: expected }, output: "" });
    certifyMove(entry, operation, out, flags);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}

test("unsupported patterns and templates stop even on misses", () => {
  for (const [pattern, replacement = "ok", input = "ab"] of [
    [/ab./g],
    [/ab+/g],
    [/ab|cd/g],
    [/^ab/],
    [/ab\d/],
    [/ab/i],
    [/ab/gy],
    [/ab/, "$1"],
    [/ab/g, "$'"],
    [/absent/g, "$<name>"],
    [/ab/, "x".repeat(257)],
    [/ab/g, "x", "a".repeat(1025)],
    [new RegExp("a".repeat(257))],
  ]) {
    const source =
      "const re = " + pattern + "; " + JSON.stringify(input) + ".replace(re," + JSON.stringify(replacement) + ");";
    const { entry, operation, out } = stageMove(source, [0]);
    const verdict = strictRefusal([...flags, entry, operation, out]);
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, "unimplemented host function String.prototype.replace", source);
  }
});
