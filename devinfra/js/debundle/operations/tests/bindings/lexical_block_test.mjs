import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { certifyMove, strictRefusal } from "../../check_move.mjs";

function stage(source, units) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "block-"));
  const entry = path.join(dir, "entry.mjs");
  const recipe = path.join(dir, "move.json");
  writeFileSync(entry, source);
  writeFileSync(
    recipe,
    JSON.stringify([
      { source: "entry.mjs", target: "state.mjs", units, importOrder: [], imports: { "entry.mjs": ["state.mjs"] } },
    ])
  );
  return [entry, recipe, path.join(dir, "out")];
}

function check(source, units, expected) {
  const [entry, recipe, out] = stage(source, units);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: expected });
  certifyMove(entry, recipe, out);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
}

test("move a block with its array before the next write", () => {
  check('const trace = []; { trace.push("block", 2); } trace.push("after"); export { trace };', [0, 1], {
    trace: ["block", 2, "after"],
  });
});

test("a block updates its local and reads the moved binding again outside", () => {
  check(
    `const tag = 7;
    const trace = [tag];
    { let tag = 1; tag++; trace.push(tag); }
    trace.push(tag);
    export { trace };`,
    [0],
    { trace: [7, 2, 7] }
  );
});

test("escaped closures keep the same nested cell after the block moves", () => {
  check(
    `const n = 7;
     const callbacks = [];
     { let n = 1;
       { callbacks.push(() => ++n, () => n); }
     }
     export const result = [callbacks[0](), callbacks[1](), n];`,
    [0, 1, 2],
    { result: [2, 2, 7] }
  );
});

test("catch and finally keep separate bindings for escaping readers", () => {
  check(
    `const n = 7;
     const readers = [];
     try { throw 3; }
     catch (n) { readers.push(() => n); }
     finally { readers.push(() => n); }
     export const result = [readers[0](), readers[1]()];`,
    [0],
    { result: [3, 7] }
  );
});

test("each iteration captures its own loop and body cells", () => {
  check(
    `const i = 7;
     const readers = [];
     for (let i = 0; i < 2; i++) {
       let n = i + 10;
       readers.push(() => [i, n]);
     }
     export const result = [readers[0](), readers[1](), i];`,
    [0],
    { result: [[0, 10], [1, 11], 7] }
  );
});

test("a closure invoked before the local declaration cannot read the outer binding", () => {
  const args = stage("const n = 7; { const read = () => n; { read(); } let n = 1; } export { n };", [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "ReferenceError" });
  assert.equal(strictRefusal(args).reference.cause, "engine-error");
});

test("a premature read sees the uninitialized local, not the moved binding", () => {
  const args = stage("const tag = 7; { tag; let tag = 1; } export { tag };", [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "ReferenceError" });
  const verdict = strictRefusal(args);
  assert.equal(verdict.reference.cause, "engine-error");
  assert.match(verdict.reason, /uncaught engine error/);
});

test("refuse to move a block past an earlier write to the same array", () => {
  const before = 'trace.push("before");';
  const block = '{ trace.push("block"); }';
  const args = stage("const trace = [];" + before + block + "export { trace };", [0, 2]);
  const verdict = strictRefusal(args);
  assert.equal(verdict.refusal.operation, 1);
  assert.match(verdict.refusal.reason, /cannot exchange units 1 and 2/);
  assert.deepEqual(observeModule(args[0]).exports, { trace: ["before", "block"] });
  writeFileSync(args[0], "const trace = [];" + block + before + "export { trace };");
  assert.deepEqual(observeModule(args[0]).exports, { trace: ["block", "before"] });
});

test("a moved block sees its hoisted var, then initializes it in order", () => {
  check(
    `const trace = [x === undefined];
    { let n = 2; var x = n; trace.push(x); }
    export { trace, x };`,
    [0, 1],
    { trace: [true, 2], x: 2 }
  );
});

test("a skipped branch still declares its var and a bare var preserves an early write", () => {
  check(
    `x = 3; { var x; } if (false) { var y = 1; }
    export const result = [x, y === undefined];`,
    [0, 1, 2],
    { result: [3, true] }
  );
});

test("refuse to move the block away from its var writer", () => {
  const args = stage("{ var x = 1; } x++; export { x };", [0]);
  assert.deepEqual(observeModule(args[0]).exports, { x: 2 });
  const verdict = strictRefusal(args);
  assert.equal(verdict.refusal.operation, 1);
  assert.match(verdict.reason, /assignment to imported binding x/);
});

test("a catch parameter redirects the initializer write away from the module cell", () => {
  const args = stage(
    `const trace=[];
    try { throw 4; } catch (x) { var x=5; trace.push(x); }
    trace.push(x === undefined); export {trace};`,
    [0]
  );
  assert.deepEqual(observeModule(args[0]).exports, { trace: [5, true] });
  const verdict = strictRefusal(args);
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.reason, "opaque code");
});

for (const block of ["{ { var x = 1; } }", "{ function f() {} f(); }"]) {
  test("retain unsupported block: " + block, () => {
    const verdict = strictRefusal(stage("const tag = 7; " + block + " export { tag };", [0]));
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, "opaque code");
  });
}

function stageRename(source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "block-rename-"));
  const entry = path.join(dir, "entry.mjs");
  const recipe = path.join(dir, "rename.json");
  writeFileSync(entry, source);
  writeFileSync(recipe, JSON.stringify([{ op: "rename", module: "entry.mjs", binding: "f", to: "g" }]));
  return [entry, recipe, path.join(dir, "out")];
}

for (const [kind, body] of [
  ["arrow", (name) => `{ var value = 1, ${name} = () => value; }`],
  ["class", (name) => `if (true) { var ${name} = class {}, value = 1; }`],
  ["function", (name) => `for (var i = 0; i < 1; i++) { var ${name} = function () {}; }`],
]) {
  test("refuse to change the inferred name of a block " + kind, () => {
    const source = (name) => body(name) + ` export const result = ${name}.name;`;
    const args = stageRename(source("f"));
    const verdict = strictRefusal(args);
    assert.match(verdict.reason, /opaque code makes/);
    assert.deepEqual(observeModule(args[0]).exports, { result: "f" });
    writeFileSync(args[0], source("g"));
    assert.deepEqual(observeModule(args[0]).exports, { result: "g" });
  });
}

test("a block var rename preserves an explicit function name", () => {
  const [entry, recipe, out] = stageRename("if (true) { var f = function fixed() {}; } export const result = f.name;");
  const verdict = JSON.parse(execFileSync(process.env.OPERATIONS, [entry, recipe, out]));
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /var g = function fixed/);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result: "fixed" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});
