import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyStartup, debundle, strictRefusal } from "../../check_move.mjs";
import { stageSelectorSpec } from "./spec_helpers.mjs";

function stage(source, members, sourceMatches = []) {
  return stageSelectorSpec(source, [{ id: "state", members, sourceMatches }]);
}

function check(source, members, expected, sourceMatches = []) {
  const staged = stage(source, members, sourceMatches);
  const original = observeModule(staged.entry);
  assert.deepEqual(original, { output: "", exports: expected });
  certifyStartup(staged.args);
  assert.deepEqual(observeModule(path.join(staged.out, "entry.mjs")), original);
}

test("move a block with its array before the next write", () => {
  check(
    'const trace = []; { trace.push("block", 2); } trace.push("after"); export { trace };',
    ["trace"],
    { trace: ["block", 2, "after"] },
    [{ match: '{ trace.push("block", 2); }', claimStatement: true }]
  );
});

test("a block updates its local and reads the moved binding again outside", () => {
  check(
    `const tag = 7;
    const trace = [tag];
    { let tag = 1; tag++; trace.push(tag); }
    trace.push(tag);
    export { trace };`,
    ["tag"],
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
    ["n", "callbacks"],
    { result: [2, 2, 7] },
    [{ match: "{ let n = 1; { callbacks.push(() => ++n, () => n); } }", claimStatement: true }]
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
    ["n"],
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
    ["i"],
    { result: [[0, 10], [1, 11], 7] }
  );
});

test("for-of binds a fresh destructured value and shares the last body var", () => {
  check(
    `const x = 9;
     const readers = [];
     for (const { item: [x = 4] } of [{item: []}, {item: [5]}]) {
       var last = x;
       readers.push(() => [x, last]);
     }
     export const result = [readers[0](), readers[1](), x];`,
    ["x"],
    { result: [[4, 5], [5, 5], 9] }
  );
});

test("for-of hoists a shared var and does not assign it on an empty turn", () => {
  check(
    `const readers = [];
     const before = x === undefined;
     for (var x of [1, 2]) readers.push(() => x);
     for (x of []) throw 1;
     export const result = [before, readers[0](), readers[1](), x];`,
    ["readers"],
    { result: [true, 2, 2, 2] }
  );
});

test("loop assignment patterns write existing cells in field and element order", () => {
  check(
    `const trace = [];
     let left, right;
     for ({a: left, b: right} of [{a: 1, get b() { return left + 1; }}]) trace.push(left, right);
     for ([left, , right] of [[3, 4, 5]]) trace.push(left, right);
     for ({length: left} in {abc: 1}) trace.push(left);
     export { trace };`,
    ["trace"],
    { trace: [1, 2, 3, 5, 3] }
  );
});

for (const [head, source, expected] of [
  ["[x = 1]", "[[]]", 1],
  ["[...x]", "[[2, 3]]", [2, 3]],
  ["[[x]]", "[[[2]]]", 2],
]) {
  test(`retain an unsupported for-of assignment to ${head}`, () => {
    const staged = stage(`const src = ${source}; let x; for (${head} of src) {} export {x};`, ["src"]);
    assert.deepEqual(observeModule(staged.entry).exports, { x: expected });
    assert.equal(strictRefusal(staged.args).reference.reason, "opaque code");
  });
}

test("for-of shadows its head before acquiring the iterator", () => {
  const staged = stage("const x = [1]; for (let x of x) {} export { x };", ["x"]);
  assert.deepEqual(observeModule(staged.entry), { output: "", error: "ReferenceError" });
  assert.equal(strictRefusal(staged.args).reference.cause, "engine_error");
});

test("for-of reads the value before assignment and closes the iterator on break", () => {
  const staged = stageSelectorSpec(
    `const trace = [];
     const box = {};
     const src = { [Symbol.iterator]() {
       trace.push("open");
       return {
         next() { trace.push("next"); return { get value() { trace.push("value"); return 7; } }; },
         return() { trace.push("close"); return {}; }
       };
     } };
     for (box[(trace.push("key"), "x")] of src) { trace.push(box.x); break; }
     export { trace };`,
    [{ id: "state", members: ["trace"] }],
    { host: { builtins: ["ecmascript"] } }
  );
  const original = observeModule(staged.entry);
  assert.deepEqual(original.exports, { trace: ["open", "next", "value", "key", 7, "close"] });
  certifyStartup(staged.args);
  assert.deepEqual(observeModule(path.join(staged.out, "entry.mjs")), original);
});

test("a destructured for initializer is copied before update while body vars stay shared", () => {
  check(
    `const trace = [];
     const readers = [];
     const i = 9;
     const before = last === undefined;
     for (let { start: i = 0 } = {}; (trace.push("test"), i < 3); trace.push("update"), i++) {
       var last = i;
       readers.push(() => [i, last]);
       if (!i) continue;
       break;
     }
     export const result = [before, readers[0](), readers[1](), i, trace];`,
    ["trace"],
    { result: [true, [0, 1], [1, 1], 9, ["test", "update", "test"]] }
  );
});

test("a skipped for without an initializer hoists its body var without assigning it", () => {
  check(
    `const run = false;
     for (; run;) { var result = 1; }
     export const skipped = result === undefined;`,
    ["run"],
    { skipped: true }
  );
});

for (const kind of ["const", "let"]) {
  test(`a for-in ${kind} key stays fresh while the body var is shared across continue and break`, () => {
    check(
      `const key = "outer";
       const readers = [];
       const before = last === undefined;
       for (${kind} key in { a: 1, b: 2, c: 3 }) {
         var last = key;
         readers.push(() => [key, last]);
         if (key === "a") continue;
         break;
       }
       export const result = [before, readers[0](), readers[1](), readers.length, key];`,
      ["key"],
      { result: [true, ["a", "b"], ["b", "b"], 2, "outer"] }
    );
  });

  test(`top-level for-in captures each ${kind} key separately and preserves the outer binding`, () => {
    check(
      `const key = "outer";
       const readers = [];
       const src = { a: 1, b: 2 };
       for (${kind} key in src) readers.push(() => key);
       export const result = [readers[0](), readers[1](), key];`,
      ["key"],
      { result: ["a", "b", "outer"] }
    );
  });

  test(`the ${kind} head shadows the outer name while evaluating the for-in source`, () => {
    const staged = stage(`const key = { a: 1 }; for (${kind} key in key) {} export { key };`, ["key"]);
    assert.deepEqual(observeModule(staged.entry), { output: "", error: "ReferenceError" });
    assert.equal(strictRefusal(staged.args).reference.cause, "engine_error");
  });
}

test("for-in binds each string key after evaluating the source", () => {
  check(
    `const trace = [];
     const readers = [];
     for (const { [(trace.push("key"), "length")]: size, 0: first } in (trace.push("source"), {a: 1, bc: 2})) {
       readers.push(() => [first, size]);
     }
     export const result = [trace, readers[0](), readers[1]()];`,
    ["trace"],
    {
      result: [
        ["source", "key", "key"],
        ["a", 1],
        ["b", 2],
      ],
    }
  );
});

test("all names in a for-in pattern shadow the source before the first key", () => {
  const staged = stage("const src = {}; for (let {0: x, length: src} in src) {} export {src};", ["src"]);
  assert.deepEqual(observeModule(staged.entry), { output: "", error: "ReferenceError" });
  assert.equal(strictRefusal(staged.args).reference.cause, "engine_error");
});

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
    ["trace", "readers", "key"],
    { trace: [true, "a", "b", "b", "b", "b", "after"], key: "after" },
    ["trace.push(readers[0](), readers[1](), readers[2]());", 'key = "after";', "trace.push(readers[1]());"].map(
      (match) => ({ match, claimStatement: true })
    )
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
    ["src"],
    { empty: "before", key: "a" }
  );
});

test("retain a for-in whose nested var initializer writes a catch parameter", () => {
  const staged = stage(
    `const seen = [];
     for (var key in { a: 1 }) {
       try { throw 1; } catch (x) { var x = key; seen.push(x); }
     }
     seen.push(x === undefined); export { seen };`,
    ["seen"]
  );
  assert.deepEqual(observeModule(staged.entry).exports, { seen: ["a", true] });
  assert.equal(strictRefusal(staged.args).reference.reason, "opaque code");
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
    ["trace"],
    { trace: ["source", "local", "a", "local", "b"], key: "b" }
  );
});

test("for-in assigns a constant only when enumeration produces a key", () => {
  const source = (src) => `const src = ${src}; const key = "before"; for (key in src) {} export { key };`;
  check(source("{}"), ["src"], { key: "before" });
  const staged = stage(source("{ a: 1 }"), ["src"]);
  assert.deepEqual(observeModule(staged.entry), { output: "", error: "TypeError" });
  assert.equal(strictRefusal(staged.args).reference.cause, "engine_error");
});

test("refuse to separate a for-in assignment from its writable binding", () => {
  const staged = stage('let key = ""; for (key in { a: 1 }) {} export { key };', ["key"]);
  assert.deepEqual(observeModule(staged.entry).exports, { key: "a" });
  assert.match(strictRefusal(staged.args).reason, /assignment to imported binding key/);
});

test("retain a for-in assignment to an unresolved identifier", () => {
  const staged = stage("const src = { a: 1 }; for (missing in src) {}", ["src"]);
  assert.deepEqual(observeModule(staged.entry), { output: "", error: "ReferenceError" });
  assert.equal(strictRefusal(staged.args).reference.reason, "opaque code");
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
    ["obj"],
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
      ["trace"],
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
      ["readers"],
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
      ["src"],
      { result: [true, true] }
    );
  });
}

test("retain a member for-in with a nested var writing a catch parameter", () => {
  const staged = stage(
    `const obj = {};
     for (obj.key in { a: 1 }) {
       try { throw 1; } catch (x) { var x = obj.key; obj.caught = x; }
     }
     export { obj };`,
    ["obj"]
  );
  assert.deepEqual(observeModule(staged.entry).exports, { obj: { key: "a", caught: "a" } });
  assert.equal(strictRefusal(staged.args).reference.reason, "opaque code");
});

test("a for-in key can be reassigned only with a mutable binding", () => {
  const source = (kind) => `const src = { a: 1 };
    let seen = "";
    for (${kind} key in src) { key = "changed"; seen = key; }
    export { seen };`;
  check(source("let"), ["src"], { seen: "changed" });
  const staged = stage(source("const"), ["src"]);
  assert.deepEqual(observeModule(staged.entry), { output: "", error: "TypeError" });
  assert.equal(strictRefusal(staged.args).reference.cause, "engine_error");
});

test("a closure invoked before the local declaration cannot read the outer binding", () => {
  const staged = stage("const n = 7; { const read = () => n; { read(); } let n = 1; } export { n };", ["n"]);
  assert.deepEqual(observeModule(staged.entry), { output: "", error: "ReferenceError" });
  assert.equal(strictRefusal(staged.args).reference.cause, "engine_error");
});

test("a premature read sees the uninitialized local, not the moved binding", () => {
  const staged = stage("const tag = 7; { tag; let tag = 1; } export { tag };", ["tag"]);
  assert.deepEqual(observeModule(staged.entry), { output: "", error: "ReferenceError" });
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.reference.cause, "engine_error");
  assert.match(verdict.reason, /uncaught engine error/);
});

test("refuse to move a block past an earlier write to the same array", () => {
  const before = 'trace.push("before");';
  const block = '{ trace.push("block"); }';
  const staged = stage(
    "const trace = [];" + before + block + "export { trace };",
    ["trace"],
    [{ match: block, claimStatement: true }]
  );
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.refusal.operation, 1);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.deepEqual(observeModule(staged.entry).exports, { trace: ["before", "block"] });
  writeFileSync(staged.entry, "const trace = [];" + block + before + "export { trace };");
  assert.deepEqual(observeModule(staged.entry).exports, { trace: ["block", "before"] });
});

test("a moved block sees its hoisted var, then initializes it in order", () => {
  check(
    `const trace = [x === undefined];
    { let n = 2; var x = n; trace.push(x); }
    export { trace, x };`,
    ["trace", "x"],
    { trace: [true, 2], x: 2 }
  );
});

test("a skipped branch still declares its var and a bare var preserves an early write", () => {
  const staged = stageSelectorSpec(
    `x = 3; { var x; } if (false) { var y = 1; }
    export const result = [x, y === undefined];`,
    [{ id: "state", members: ["x", "y"], sourceMatches: [{ match: "x = 3;", claimStatement: true }] }]
  );
  const original = observeModule(staged.entry);
  assert.deepEqual(original, { output: "", exports: { result: [3, true] } });
  certifyStartup(staged.args);
  assert.deepEqual(observeModule(path.join(staged.out, "entry.mjs")), original);
});

test("refuse to move the block away from its var writer", () => {
  const staged = stage("{ var x = 1; } x++; export { x };", ["x"]);
  assert.deepEqual(observeModule(staged.entry).exports, { x: 2 });
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.refusal.operation, 1);
  assert.match(verdict.reason, /assignment to imported binding x/);
});

test("a catch parameter redirects the initializer write away from the module cell", () => {
  const staged = stage(
    `const trace=[];
    try { throw 4; } catch (x) { var x=5; trace.push(x); }
    trace.push(x === undefined); export {trace};`,
    ["trace", "x"]
  );
  assert.deepEqual(observeModule(staged.entry).exports, { trace: [5, true] });
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.reason, "opaque code");
});

for (const block of ["{ { var x = 1; } }", "{ function f() {} f(); }"]) {
  test("retain unsupported block: " + block, () => {
    const verdict = strictRefusal(stage("const tag = 7; " + block + " export { tag };", ["tag"]).args);
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, "opaque code");
  });
}

function stageRename(source) {
  return stageSelectorSpec(source, [{ id: "worker", members: [{ name: "f", readableName: "g" }] }], {
    flags: ["--renames=on"],
  });
}

for (const [kind, body] of [
  ["arrow", (name) => `{ var value = 1, ${name} = () => value; }`],
  ["class", (name) => `if (true) { var ${name} = class {}, value = 1; }`],
  ["function", (name) => `for (var i = 0; i < 1; i++) { var ${name} = function () {}; }`],
]) {
  test("refuse to change the inferred name of a block " + kind, () => {
    const source = (name) => body(name) + ` export const result = ${name}.name;`;
    const staged = stageRename(source("f"));
    const verdict = strictRefusal(staged.args);
    assert.match(verdict.reason, /opaque code makes/);
    assert.deepEqual(observeModule(staged.entry).exports, { result: "f" });
    writeFileSync(staged.entry, source("g"));
    assert.deepEqual(observeModule(staged.entry).exports, { result: "g" });
  });
}

test("a block var rename preserves an explicit function name", () => {
  const staged = stageRename("if (true) { var f = function fixed() {}; } export const result = f.name;");
  const verdict = debundle(staged.args);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(staged.out, "main", "worker.mjs"), "utf8"), /var g = function fixed/);
  const original = observeModule(staged.entry);
  assert.deepEqual(original, { output: "", exports: { result: "fixed" } });
  assert.deepEqual(observeModule(path.join(staged.out, "entry.mjs")), original);
});
