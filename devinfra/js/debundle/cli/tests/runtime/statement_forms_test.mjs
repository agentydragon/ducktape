import assert from "node:assert/strict";
import { test } from "node:test";

import { certifyEquivalence } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

// YAML selectors move the declarations into a module that runs before the entry.
for (const { form, unsafe } of [
  {
    // Moving `y` ahead of `x` needs the value that `in` gave.
    form: "`in` on a local object",
    unsafe: {
      rows: ["const box = {};", "box.k = 1;", 'const x = "k" in box;', "const y = 7;"],
      selectors: [binding("box"), binding("x")],
    },
  },
  {
    // Moving `y` ahead of `x` needs the number that the loop computed.
    form: "a `while` loop in a local call",
    unsafe: {
      rows: [
        "let n = 0;",
        "const f = () => { while (n < 2) { n += 1; } return n; };",
        "const x = f();",
        "const y = n;",
      ],
      selectors: [binding("n"), binding("f"), binding("y")],
    },
  },
  {
    form: "a getter",
    unsafe: {
      rows: [
        "const box = { n: 0, get k() { this.n = this.n + 1; return 1; } };",
        "const x = box.k;",
        "const y = box.n;",
      ],
      selectors: [binding("box"), binding("y")],
    },
  },
  {
    form: "a setter",
    unsafe: {
      rows: ["const box = { n: 0, set k(v) { this.n = v; } };", "box.k = 3;", "const y = box.n;", "const x = 1;"],
      selectors: [binding("box"), binding("y")],
    },
  },
]) {
  const stage = ({ rows, selectors }) =>
    stageSpec([...rows, "export { x, y };"].join("\n"), selectors, { owner: "moved" });

  test(`${form}: refuses a move past it that changes a value`, () => {
    const spec = stage(unsafe);
    const verdict = certifyEquivalence(specArgs(spec), 1);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}
