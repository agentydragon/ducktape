import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

import { certifyEquivalence, movedLeaf, stageMove } from "../../check_move.mjs";

const load = async (file) => ({ ...(await import(pathToFileURL(file))) });

// `units` move to a module that runs before the rest of the entry.
for (const { form, level, safe, unsafe } of [
  {
    // Moving `y` ahead of `x` needs the value that `in` gave.
    form: "`in` on a local object",
    level: "all-outcomes",
    safe: {
      rows: ["const box = { k: 1 };", 'const has = "k" in box;', "const x = has ? 1 : 2;", "const y = has ? 3 : 4;"],
      units: [0, 1, 3],
    },
    unsafe: {
      rows: ["const box = {};", "box.k = 1;", 'const x = "k" in box;', "const y = 7;"],
      units: [0, 2],
    },
  },
  {
    // Moving `y` ahead of `x` needs the number that the loop computed.
    form: "a `while` loop in a local call",
    level: "all-outcomes",
    safe: {
      rows: [
        "const f = () => { let n = 0; while (n < 2) { n += 1; } return n; };",
        "const m = f();",
        "const x = m + 1;",
        "const y = m * 2;",
      ],
      units: [0, 1, 3],
    },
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
    level: "up-to-stop",
    safe: {
      rows: ["const box = { get k() { return 1; } };", "const x = box.k;", "const y = 7;"],
      units: [2],
    },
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
    level: "up-to-stop",
    safe: {
      rows: ["const box = { n: 0, set k(v) { this.n = v; } };", "box.k = 3;", "const y = 7;", "const x = box.n;"],
      units: [2],
    },
    unsafe: {
      rows: ["const box = { n: 0, set k(v) { this.n = v; } };", "box.k = 3;", "const y = box.n;", "const x = 1;"],
      units: [0, 2],
    },
  },
]) {
  const stage = ({ rows, units }) => stageMove([...rows, "export { x, y };"].join("\n"), units, movedLeaf);

  test(`${form}: accepts a move past it that it does not affect`, async () => {
    const { entry, operation, out } = stage(safe);
    certifyEquivalence([entry, operation, out], 0, level);
    assert.deepEqual(await load(path.join(out, "entry.mjs")), await load(entry));
  });

  test(`${form}: refuses a move past it that changes a value`, () => {
    const { entry, operation, out } = stage(unsafe);
    const verdict = certifyEquivalence([entry, operation, out], 1);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}
