import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { movedLeaf, certifyMove, stageMove, strictRefusal, standardBuiltins } from "../../check_move.mjs";

const flags = standardBuiltins;

for (const [input, pattern, replacement] of [
  ["circle", /circle/g, "ring"],
  ["xyxy", /[xy]/g, ""],
  ["x".repeat(4095) + "z", /[yz]/g, "$&".repeat(2048)],
  ["a".repeat(4096), new RegExp("[" + "b".repeat(128) + "]", "g"), "x"],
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
  ["x".repeat(4092) + "MARK", /MARK/g, "tag:".repeat(128) + "$&"],
  ["ab-ab", /ab/g, "x".repeat(512) + "$)"],
  ["ab".repeat(2048), /ab/, "y".repeat(4096)],
  ["mark".repeat(1024), /missing/g, "x".repeat(4096)],
]) {
  test("fixed replacement: " + pattern, () => {
    const expected = input.replace(pattern, replacement);
    const source = `
      const re = ${pattern};
      export const value = ${JSON.stringify(input)}.replace(re, ${JSON.stringify(replacement)});
      if (value !== ${JSON.stringify(expected)} || re.lastIndex !== 0) throw 1;
    `;
    const { entry, operation, out } = stageMove(source, [0], movedLeaf);
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { value: expected }, output: "" });
    certifyMove(entry, operation, out, flags);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}

test("unsupported patterns and templates stop even on misses", () => {
  for (const [pattern, replacement = "ok", input = "ab"] of [
    [/ab./g],
    [/x/g, "", "a".repeat(4097)],
    [/[xy]/g, "b".repeat(4097)],
    [new RegExp("[" + "a".repeat(255) + "]", "g")],
    [new RegExp("[" + "b".repeat(129) + "]", "g"), "", "a".repeat(4096)],
    // A copied miss takes the output one unit over the limit.
    [/[xy]/g, "$&".repeat(512), "xy".repeat(128) + "!"],
    [/ab+/g],
    [/ab|cd/g],
    [/^ab/],
    [/ab\d/],
    [/ab/i],
    [/ab/gy],
    [/ab/, "$1"],
    [/ab/g, "$'"],
    [/absent/g, "$<name>"],
    [/ab/, "x".repeat(4097)],
    [/ab/g, "x", "a".repeat(4097)],
    // Repeated 129-unit prefix checks exceed the search allowance.
    [new RegExp("a".repeat(128) + "b", "g"), "x", "a".repeat(4096)],
    // A single expanded match, or all hits combined, can exceed 128 Ki units.
    [new RegExp("a".repeat(128)), "$&".repeat(1025), "a".repeat(128)],
    [/ab/g, "x".repeat(512), "ab".repeat(256) + "!"],
    [new RegExp("a".repeat(257))],
  ]) {
    const source =
      "const re = " + pattern + "; " + JSON.stringify(input) + ".replace(re," + JSON.stringify(replacement) + ");";
    const { entry, operation, out } = stageMove(source, [0], movedLeaf);
    const verdict = strictRefusal([...flags, entry, operation, out]);
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, "unimplemented host function %String.prototype.replace%", source);
  }
});
