import assert from "node:assert/strict";
import { test } from "node:test";

import { certifyEquivalence, movedLeaf, stageMove } from "../../check_move.mjs";

// `units` move to a module that runs before the rest of the entry.
for (const { form, unsafe } of [
  {
    // Moving `y` ahead of `x` needs the value that `in` gave.
    form: "`in` on a local object",
    unsafe: {
      rows: ["const box = {};", "box.k = 1;", 'const x = "k" in box;', "const y = 7;"],
      units: [0, 2],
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
      units: [0, 1, 3],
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
      units: [0, 2],
    },
  },
  {
    form: "a setter",
    unsafe: {
      rows: ["const box = { n: 0, set k(v) { this.n = v; } };", "box.k = 3;", "const y = box.n;", "const x = 1;"],
      units: [0, 2],
    },
  },
]) {
  const stage = ({ rows, units }) => stageMove([...rows, "export { x, y };"].join("\n"), units, movedLeaf);

  test(`${form}: refuses a move past it that changes a value`, () => {
    const { entry, operation, out } = stage(unsafe);
    const verdict = certifyEquivalence([entry, operation, out], 1);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}
