import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import {
  movedLeaf,
  movedReadingEntry,
  certify,
  refuseSchedule,
  refuseStagedSchedule,
  stageMove,
  strictRefusal,
  standardBuiltins,
} from "../../check_move.mjs";

// Top-level statements that are neither declarations nor expression statements
// stay in place while a neighbouring unit moves.
for (const [kind, statement, expected] of [
  ["`switch`", 'switch (a) { case 2: trace.push("two", a); break; default: trace.push("other"); }', ["two", 2]],
  ["labeled block", 'done: { if (a > 1) break done; trace.push("unreached"); } trace.push("after");', ["after"]],
  ["labeled loop", "outer: for (let i = 0; ; i++) { for (;;) { if (i < a) continue outer; break outer; } }", []],
  ["`switch` with a lexical case declaration", "switch (a) { case 2: let q = a + 1; trace.push(q); }", [3]],
  ["empty and `debugger` statements", "; debugger;", []],
]) {
  test(`move a constant past a retained ${kind}`, () => {
    const source = `const a = 2; const trace = []; ${statement} export { a, trace };`;
    const { entry, operation, out } = stageMove(source, [0], movedLeaf);
    const verdict = certify(entry, operation, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      assert.deepEqual(observeModule(file), { output: "", exports: { a: 2, trace: expected } });
    }
  });
}

// Each source also guards the expected result during startup: a wrong
// case selection or scope must not get a normal-completion certificate.
for (const [name, body, expected] of [
  [
    "evaluate the discriminant once outside the case environment",
    `let q = a;
     switch (q++) {
       case 1: throw 1;
       case 2: let q = 6; result = q; break;
       default: throw 2;
     }
     if (q !== 3) throw 3;`,
    6,
  ],
  [
    "share a cell between a case test closure and a later initializer",
    `let read;
     switch (a) {
       case (read = () => q, 1): throw 1;
       case 2: const q = a + 3;
     }
     result = read();`,
    5,
  ],
  [
    "fall through without running further tests",
    `switch (a) {
       case 2: let q = a;
       case q++: q += 3;
       default: result = q;
     }`,
    5,
  ],
  ["skip unmatched initializers without a default", `switch (a) { case "2": let q = ++result; }`, 0],
  [
    "choose a trailing default after all tests miss",
    `switch (a) { case 1: throw 1; default: const q = a; result = q; }`,
    2,
  ],
  [
    "propagate a return past the switch",
    `function pick(n) {
       switch (n) { case 2: const q = n + 1; return q; }
       throw 1;
     }
     result = pick(a);`,
    3,
  ],
  [
    "pass continue to the enclosing loop and consume only switch break",
    `for (let i = 0; i < a; i++) {
       switch (i) { case 0: let q = i; continue; default: break; }
       result++;
     }`,
    1,
  ],
]) {
  test("lexical switch: " + name, () => {
    const source = `const a = 2; let result = 0; ${body} if (result !== ${expected}) throw 0; export { result };`;
    const { entry, operation, out } = stageMove(source, [0], movedLeaf);
    certify(entry, operation, out);
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      assert.deepEqual(observeModule(file), { output: "", exports: { result: expected } });
    }
  });
}

for (const [name, statement, error] of [
  ["a test reads a later declaration", "switch (a) { case q: break; default: let q = 1; }", "ReferenceError"],
  ["a matched body reads a skipped binding", "switch (a) { case 1: let q = 1; case 2: q; }", "ReferenceError"],
  ["default reads a skipped binding", "switch (a) { case 1: const q = 1; default: q; }", "ReferenceError"],
  ["a const cannot be reassigned", "switch (a) { case 2: const q = a; q++; }", "TypeError"],
]) {
  test("lexical switch throws: " + name, () => {
    const { entry, operation, out } = stageMove(`const a = 2; const q = 3; ${statement} export { a };`, [0], movedLeaf);
    const verdict = strictRefusal([entry, operation, out]);
    assert.equal(verdict.reference.cause, "engine-error");
    assert.equal(verdict.reference.position, 2);
    assert.deepEqual(observeModule(entry), { output: "", error });
  });
}

for (const [name, clauses] of [
  ["a class", "case 2: let q = a; class C {}"],
  ["a function", "case 2: let q = a; function f() { return q; }"],
  ["destructuring", "case 2: const [q] = [a];"],
  ["a nontrailing default", "default: let q = a; case 2: break;"],
]) {
  test("lexical switch stays unsupported: " + name, () => {
    const { entry, operation, out } = stageMove(`const a = 2; switch (a) { ${clauses} } export { a };`, [0], movedLeaf);
    const verdict = strictRefusal([entry, operation, out]);
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reference.reason, /opaque code/);
    assert.deepEqual(observeModule(entry), { output: "", exports: { a: 2 } });
  });
}

test("refuse to move a reader before a lexical switch writes its input", () => {
  const source = `
    let value = 0;
    switch (1) { case 1: const next = value + 1; value = next; }
    const snapshot = [value];
    export { snapshot };
  `;
  const { entry, operation, out } = stageMove(source, [2], movedReadingEntry);
  refuseStagedSchedule([entry, operation, out]);
  assert.deepEqual(observeModule(entry), { output: "", exports: { snapshot: [1] } });
});

// The Node realm supplies TypeError and the ECMAScript promise resolves String.
test("retained throw: strict startup refuses the throw, both Node modules throw TypeError", () => {
  const { entry, operation, out } = stageMove(
    "const a = 2; throw new TypeError(String(a)); export { a };",
    [0],
    movedLeaf
  );
  const flags = [...standardBuiltins, "--reference-error-realm", "node"];
  const args = [...flags, entry, operation];
  const strict = strictRefusal([...args, out + "-strict"]);
  assert.equal(strict.referenceErrorRealm, "node");
  assert.ok(strict.hostPromises.some(({ id }) => id === "ecmascript"));
  assert.equal(strict.guarantee, "all-outcomes");
  assert.equal(strict.reference.end, "threw");
  assert.equal(strict.reference.position, 1);
  assert.equal(strict.reason, "reference startup threw at schedule position 1");

  // Only the existing placement preview emits a module for comparison in Node.
  const preview = JSON.parse(execFileSync(process.env.DEBUNDLE, ["--placement-only", ...args, out]));
  assert.equal(preview.status, "accepted");
  assert.equal(preview.mode, "placement-only");
  assert.equal(preview.certificateStartup, undefined);
  assert.equal(preview.guarantee, strict.guarantee);
  assert.deepEqual(preview.guarantees, strict.guarantees);
  assert.deepEqual(preview.reference, strict.reference);
  assert.equal(preview.referenceErrorRealm, "node");
  assert.ok(preview.hostPromises.some(({ id }) => id === "ecmascript"));
  assert.deepEqual(preview.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", error: "TypeError" });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

for (const [name, source] of [
  ["a labeled block's reader moved ahead of it", "let n = 0; up: { n++; break up; } const k = [n]; export { k };"],
  [
    "an effect moved ahead of a retained `switch`",
    'function mark(x) { mark.last = x; return x; } switch (1) { case 1: mark("switch"); } const c = mark(2); export { c, mark };',
  ],
]) {
  test("refuse " + name, () => refuseSchedule(source, [2], movedReadingEntry));
}

// Direct eval reads cells that static lowering cannot see, so moving `a`
// without importing it back would change what the retained unit observes.
for (const [name, source] of [
  [
    "a module with a direct `eval` in a `switch`",
    'const a = 2; let result; switch (1) { default: result = eval("a"); } export { result };',
  ],
  [
    "a module with a direct `eval` in a retained declaration",
    'const a = 2; const b = [eval("a")]; export const result = b[0];',
  ],
]) {
  test("refuse " + name, () => {
    const { entry, operation, out } = stageMove(source, [0], movedLeaf);
    const verdict = strictRefusal([entry, operation, out]);
    assert.match(verdict.reason, /direct `eval`/);
  });
}

test("refuse a graph module with a direct `eval` in a retained declaration", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "eval-graph-"));
  const entry = path.join(tmp, "entry.js");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, 'import { result } from "./provider.js"; export { result };');
  writeFileSync(path.join(tmp, "provider.js"), 'const peer = 7; const b = [eval("peer")]; export const result = b[0];');
  writeFileSync(
    ops,
    JSON.stringify([
      {
        source: "provider.js",
        target: "seed.mjs",
        units: [0],
        importOrder: [],
        imports: { "provider.js": ["seed.mjs"], "entry.js": ["provider.js"] },
      },
    ])
  );
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.reason, /provider\.js: [^\n]*direct `eval`/);
});
