import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyMove, debundle, strictRefusal } from "../../check_move.mjs";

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

for (const kind of ["const", "let"]) {
  test(`top-level for-in captures each ${kind} key separately and preserves the outer binding`, () => {
    check(
      `const key = "outer";
       const readers = [];
       const src = { a: 1, b: 2 };
       for (${kind} key in src) readers.push(() => key);
       export const result = [readers[0](), readers[1](), key];`,
      [0],
      { result: ["a", "b", "outer"] }
    );
  });

  test(`the ${kind} head shadows the outer name while evaluating the for-in source`, () => {
    const args = stage(`const key = { a: 1 }; for (${kind} key in key) {} export { key };`, [0]);
    assert.deepEqual(observeModule(args[0]), { output: "", error: "ReferenceError" });
    assert.equal(strictRefusal(args).reference.cause, "engine_error");
  });
}

test("a moved for-in shares one hoisted var with earlier and later readers", () => {
  check(
    `const trace = [key === undefined];
     const readers = [() => key];
     for (var key in { a: 1, b: 2 }) {
       trace.push(key);
       readers.push(() => key);
     }
     trace.push(readers[0](), readers[1](), readers[2]());
     key = "after";
     trace.push(readers[1]());
     export { trace, key };`,
    [0, 1, 2, 3, 4, 5],
    { trace: [true, "a", "b", "b", "b", "b", "after"], key: "after" }
  );
});

test("empty for-in preserves an early write and a redeclared var sees its previous value on the right", () => {
  check(
    `const src = {};
     empty = "before";
     for (var empty in src) throw 1;
     var key = { a: 1 };
     for (var key in key) {}
     export { empty, key };`,
    [0],
    { empty: "before", key: "a" }
  );
});

test("retain a for-in whose nested var initializer writes a catch parameter", () => {
  const args = stage(
    `const seen = [];
     for (var key in { a: 1 }) {
       try { throw 1; } catch (x) { var x = key; seen.push(x); }
     }
     seen.push(x === undefined); export { seen };`,
    [0]
  );
  assert.deepEqual(observeModule(args[0]).exports, { seen: ["a", true] });
  assert.equal(strictRefusal(args).reference.reason, "opaque code");
});

test("for-in reads its source once before assigning the existing key outside the body scope", () => {
  check(
    `const trace = [];
     let key = { a: 1, b: 2 };
     const read = () => key;
     for (key in (trace.push("source"), key)) {
       const key = "local";
       trace.push(key, read());
     }
     export { trace, key };`,
    [0],
    { trace: ["source", "local", "a", "local", "b"], key: "b" }
  );
});

test("for-in assigns a constant only when enumeration produces a key", () => {
  const source = (src) => `const src = ${src}; const key = "before"; for (key in src) {} export { key };`;
  check(source("{}"), [0], { key: "before" });
  const args = stage(source("{ a: 1 }"), [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "TypeError" });
  assert.equal(strictRefusal(args).reference.cause, "engine_error");
});

test("refuse to separate a for-in assignment from its writable binding", () => {
  const args = stage('let key = ""; for (key in { a: 1 }) {} export { key };', [0]);
  assert.deepEqual(observeModule(args[0]).exports, { key: "a" });
  assert.match(strictRefusal(args).reason, /assignment to imported binding key/);
});

test("retain a for-in assignment to an unresolved identifier", () => {
  const args = stage("const src = { a: 1 }; for (missing in src) {}", [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "ReferenceError" });
  assert.equal(strictRefusal(args).reference.reason, "opaque code");
});

test("for-in writes the outer member before the body shadows its receiver", () => {
  check(
    `const obj = {};
     const seen = [];
     const read = () => obj.key;
     for (obj.key in { a: 1, b: 2 }) {
       const obj = { key: "inner" };
       seen.push(read(), obj.key);
     }
     export { seen, obj };`,
    [0],
    { seen: ["a", "inner", "b", "inner"], obj: { key: "b" } }
  );
});

test("for-in evaluates the source once and the receiver and property in order per key", () => {
  for (const [source, trace] of [
    ["{}", ["source"]],
    ["{ a: 1, b: 2 }", ["source", "base", "property", "a", "base", "property", "b"]],
  ]) {
    check(
      `const trace = [];
       const obj = {};
       for ((trace.push("base"), obj)[(trace.push("property"), "key")] in (trace.push("source"), ${source})) {
         trace.push(obj.key);
       }
       export { trace };`,
      [0],
      { trace }
    );
  }
});

for (const target of ["key", "box.key"]) {
  test(`for-in assigning ${target} shares a body var but captures each block local separately`, () => {
    check(
      `const readers = [];
       let key;
       const box = {};
       var last = "before";
       const current = "outer";
       for (${target} in { a: 1, b: 2 }) {
         var last = ${target};
         const current = last;
         readers.push(() => [last, current]);
       }
       export const result = [readers[0](), readers[1](), last, current];`,
      [0],
      { result: [["b", "a"], ["b", "b"], "b", "outer"] }
    );
  });

  test(`empty for-in assigning ${target} hoists its body var without running the initializer`, () => {
    check(
      `const src = {};
       let key;
       const box = {};
       const before = last === undefined;
       for (${target} in src) { var last = "visited"; }
       export const result = [before, last === undefined];`,
      [0],
      { result: [true, true] }
    );
  });
}

test("retain a member for-in with a nested var writing a catch parameter", () => {
  const args = stage(
    `const obj = {};
     for (obj.key in { a: 1 }) {
       try { throw 1; } catch (x) { var x = obj.key; obj.caught = x; }
     }
     export { obj };`,
    [0]
  );
  assert.deepEqual(observeModule(args[0]).exports, { obj: { key: "a", caught: "a" } });
  assert.equal(strictRefusal(args).reference.reason, "opaque code");
});

test("a for-in key can be reassigned only with a mutable binding", () => {
  const source = (kind) => `const src = { a: 1 };
    let seen = "";
    for (${kind} key in src) { key = "changed"; seen = key; }
    export { seen };`;
  check(source("let"), [0], { seen: "changed" });
  const args = stage(source("const"), [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "TypeError" });
  assert.equal(strictRefusal(args).reference.cause, "engine_error");
});

test("a closure invoked before the local declaration cannot read the outer binding", () => {
  const args = stage("const n = 7; { const read = () => n; { read(); } let n = 1; } export { n };", [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "ReferenceError" });
  assert.equal(strictRefusal(args).reference.cause, "engine_error");
});

test("a premature read sees the uninitialized local, not the moved binding", () => {
  const args = stage("const tag = 7; { tag; let tag = 1; } export { tag };", [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "ReferenceError" });
  const verdict = strictRefusal(args);
  assert.equal(verdict.reference.cause, "engine_error");
  assert.match(verdict.reason, /uncaught engine error/);
});

test("refuse to move a block past an earlier write to the same array", () => {
  const before = 'trace.push("before");';
  const block = '{ trace.push("block"); }';
  const args = stage("const trace = [];" + before + block + "export { trace };", [0, 2]);
  const verdict = strictRefusal(args);
  assert.equal(verdict.refusal.operation, 1);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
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
  const verdict = debundle([entry, recipe, out]);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /var g = function fixed/);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result: "fixed" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});
