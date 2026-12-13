import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "rename_binding");

function operations(entry, ops, out) {
  const run = spawnSync(process.env.OPERATIONS, [entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return run;
}

test("renames follow moves, rewrite callable text and keep public names", () => {
  const out = path.join(process.env.TEST_TMPDIR, "rename-split");
  const run = operations(path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["counter.mjs", "entry.mjs", "values.mjs"]);
  const counter = readFileSync(path.join(out, "counter.mjs"), "utf8");
  assert.match(counter, /count \+= values\.length;/);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /settings as config/);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "3 6 12 11 bump\n", exports: {} });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("graph renames can use the same temporary name in two modules", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-scope-"));
  const entry = path.join(tmp, "main.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    'import { read, echo, add } from "./lib.mjs"; const size = 7; export { size, read, echo, add };'
  );
  writeFileSync(
    path.join(tmp, "lib.mjs"),
    "const size = 3;\nfunction read() { return size; }\nfunction echo(size) { return size; }\n" +
      "function add(delta) { return size + delta; }\nexport { read, echo, add };\n"
  );
  const rename = (binding, to, module = "lib.mjs") => ({ op: "rename", module, binding, to });
  const start = [rename("size", "temp"), rename("size", "temp", "main.mjs")];
  writeFileSync(ops, JSON.stringify([...start, rename("temp", "limit"), rename("temp", "total", "main.mjs")]));
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const lib = readFileSync(path.join(out, "lib.mjs"), "utf8");
  assert.match(lib, /const limit = 3;/);
  assert.match(readFileSync(path.join(out, "main.mjs"), "utf8"), /const total = 7;/);
  assert.match(lib, /function read\(\) \{ return limit; \}/);
  assert.match(lib, /function echo\(size\) \{ return size; \}/);
  const { size, read, echo, add } = await import(path.join(out, "main.mjs"));
  assert.deepEqual([size, read(), echo(11)], [7, 3, 11]);
  assert.equal(add(5), 8);
  const unsafe = path.join(tmp, "unsafe");
  writeFileSync(ops, JSON.stringify([...start, rename("temp", "delta")]));
  const refused = operations(entry, ops, unsafe);
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /^operation 3: .*delta.*already names/);
  assert.equal(existsSync(unsafe), false);
});

test("a graph rename without a move rewrites the binding and keeps the importer verbatim", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-only-"));
  const entry = path.join(tmp, "main.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  const importer = '// Keep this formatting.\nimport { total } from "./lib.mjs";\nexport {total};\n';
  writeFileSync(entry, importer);
  writeFileSync(path.join(tmp, "lib.mjs"), "const base = 40;\nconst total = base + 2;\nexport { total };\n");
  writeFileSync(ops, JSON.stringify([{ op: "rename", module: "lib.mjs", binding: "base", to: "offset" }]));
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).certificateStartup.candidateCertifiedNormal, true);
  const lib = readFileSync(path.join(out, "lib.mjs"), "utf8");
  assert.match(lib, /const offset = 40;/);
  assert.match(lib, /const total = offset \+ 2;/);
  assert.doesNotMatch(lib, /\bbase\b/);
  assert.equal(readFileSync(path.join(out, "main.mjs"), "utf8"), importer);
  const { total } = await import(path.join(out, "main.mjs"));
  assert.equal(total, 42);
});

test("refuse every requested change to a binding-derived function or class name", () => {
  const named = path.join(import.meta.dirname, "fixtures", "rename_named");
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-named-"));
  const ops = path.join(tmp, "operations.json");
  const requests = JSON.parse(readFileSync(path.join(named, "operations.json"), "utf8"));
  const original = observeModule(path.join(named, "consumer.mjs"));
  assert.deepEqual(original, { output: "a B c d 4 4 6\n", exports: {} });
  for (const request of requests.filter((r) => r.op === "rename")) {
    writeFileSync(ops, JSON.stringify([request]));
    const out = path.join(tmp, request.to);
    const run = operations(path.join(named, "entry.mjs"), ops, out);
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.match(JSON.parse(run.stdout).reason, /observable name/);
    assert.equal(existsSync(out), false);
  }
  const moved = path.join(tmp, "moved");
  writeFileSync(ops, JSON.stringify(requests.filter((r) => r.source)));
  const run = operations(path.join(named, "entry.mjs"), ops, moved);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  copyFileSync(path.join(named, "consumer.mjs"), path.join(moved, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(moved, "consumer.mjs")), original);
});

test("a startup branch can observe a renamed function through its name", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-name-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(
    entry,
    `function handler() { return 7; }
const enabled = handler.name === "handler";
export { handler as run, enabled };
`
  );
  const observe = async (file) => {
    const api = await import(file);
    assert.deepEqual(Object.keys(api), ["enabled", "run"]);
    assert.equal(api.run(), 7);
    return [api.run.name, api.enabled];
  };
  const split = async (name, requests) => {
    const out = path.join(tmp, name);
    writeFileSync(ops, JSON.stringify(requests));
    const result = operations(entry, ops, out);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    return observe(path.join(out, "entry.mjs"));
  };
  const move = { source: "entry.mjs", target: "worker.mjs", units: [0] };
  const rename = { op: "rename", module: "worker.mjs", binding: "handler", to: "processItem" };
  assert.deepEqual(await observe(entry), ["handler", true]);
  assert.deepEqual(await split("moved", [move]), ["handler", true]);
  const renamed = path.join(tmp, "renamed");
  writeFileSync(ops, JSON.stringify([move, rename]));
  const refused = operations(entry, ops, renamed);
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /observable name/);
  assert.equal(existsSync(renamed), false);
});

test("a moved default export keeps its public key but an anonymous class takes the binding name", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-class-default-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(entry, "const Item = class {};\nconst Other = class Fixed {};\nexport { Item as default, Other };\n");
  const names = async (file) => {
    const api = await import(file);
    assert.deepEqual(Object.keys(api), ["Other", "default"]);
    return [api.default.name, api.Other.name];
  };
  const split = async (dir, renames) => {
    const out = path.join(tmp, dir);
    const move = { source: "entry.mjs", target: "types.mjs", units: [0, 1] };
    writeFileSync(ops, JSON.stringify([move, ...renames]));
    const run = operations(entry, ops, out);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    assert.equal(JSON.parse(run.stdout).certificateStartup.candidateCertifiedNormal, true);
    if (renames.length) {
      const types = readFileSync(path.join(out, "types.mjs"), "utf8");
      assert.match(types, /const Item = class /);
      assert.match(types, /const Alias = class Fixed /);
    }
    return names(path.join(out, "entry.mjs"));
  };
  const rename = (binding, to) => ({ op: "rename", module: "types.mjs", binding, to });
  assert.deepEqual(await names(entry), ["Item", "Fixed"]);
  assert.deepEqual(await split("moved", []), ["Item", "Fixed"]);
  assert.deepEqual(await split("renamed", [rename("Other", "Alias")]), ["Item", "Fixed"]);
  const out = path.join(tmp, "inferred");
  const move = { source: "entry.mjs", target: "types.mjs", units: [0, 1] };
  writeFileSync(ops, JSON.stringify([move, rename("Item", "Box")]));
  const refused = operations(entry, ops, out);
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /observable name/);
  assert.equal(existsSync(out), false);
});

test("a renamed alias keeps its explicit class name and shadowed parameter", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-class-self-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(
    entry,
    "const B = class Fixed {\n" +
      "  static of(v) { return new B(v); }\n" +
      "  constructor(v) { this.v = v; }\n" +
      "  same(B) { return B; }\n" +
      "  next() { return B.of(this.v + 1); }\n" +
      "}\n" +
      "export { B };\n"
  );
  writeFileSync(
    ops,
    JSON.stringify([
      { op: "rename", module: "entry.mjs", binding: "B", to: "Box" },
      { source: "entry.mjs", target: "box.mjs", units: [0] },
    ])
  );
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const box = readFileSync(path.join(out, "box.mjs"), "utf8");
  assert.match(box, /return new Box\(v\);/);
  assert.match(box, /same\(B\) \{ return B; \}/);
  assert.match(box, /return Box\.of\(this\.v \+ 1\);/);
  const { B } = await import(path.join(out, "entry.mjs"));
  assert.deepEqual([B.name, B.of(1).next().v, B.of(1).same(7)], ["Fixed", 2, 7]);
});

test("a destructuring default infers the module target name rather than the property key", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-default-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(
    entry,
    "let task;\nfunction init(opts) { ({ run: task = () => 7 } = opts); }\nexport { task, init };\n"
  );
  const move = { source: "entry.mjs", target: "worker.mjs", units: [0, 1] };
  const moved = path.join(tmp, "moved");
  writeFileSync(ops, JSON.stringify([move]));
  const run = operations(entry, ops, moved);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const api = await import(path.join(moved, "entry.mjs"));
  api.init({});
  assert.deepEqual([api.task.name, api.task()], ["task", 7]);
  const supplied = () => 11;
  api.init({ run: supplied });
  assert.equal(api.task, supplied);
  const unsafe = path.join(tmp, "unsafe");
  writeFileSync(ops, JSON.stringify([move, { op: "rename", module: "worker.mjs", binding: "task", to: "job" }]));
  const refused = operations(entry, ops, unsafe);
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /function body assigns.*task/);
  assert.equal(existsSync(unsafe), false);
});

test("a moved initializer keeps the inferred name of its exported arrow", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-inferred-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(
    entry,
    "const answer = 42;\nlet task;\nfunction init() { task = () => answer; }\nexport { task, init };\n"
  );
  const observe = async (file) => {
    const api = await import(file);
    api.init();
    return [api.task.name, api.task()];
  };
  const split = (binding, to, out) => {
    const move = { source: "entry.mjs", target: "worker.mjs", units: [0, 1, 2] };
    const rename = { op: "rename", module: "worker.mjs", binding, to };
    writeFileSync(ops, JSON.stringify([move, rename]));
    return operations(entry, ops, out);
  };
  const safe = path.join(tmp, "safe");
  const run = split("answer", "result", safe);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(safe, "worker.mjs"), "utf8"), /task = \(\) => result/);
  assert.deepEqual(await observe(entry), ["task", 42]);
  assert.deepEqual(await observe(path.join(safe, "entry.mjs")), ["task", 42]);
  const unsafe = path.join(tmp, "unsafe");
  const refused = split("task", "job", unsafe);
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /function body assigns.*task/);
  assert.equal(existsSync(unsafe), false);
});

test("a shorthand parameter keeps its key when a different module binding is renamed", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-key-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(entry, "const size = 7;\nfunction pack(size) { return { size }; }\nexport { size, pack };\n");
  writeFileSync(ops, JSON.stringify([{ op: "rename", module: "entry.mjs", binding: "size", to: "limit" }]));
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /const limit = 7;/);
  const { size, pack } = await import(path.join(out, "entry.mjs"));
  assert.equal(size, 7);
  assert.deepEqual(pack(11), { size: 11 });
});

for (const [name, source, rename, reason] of [
  [
    "a function an opaque statement declares",
    "const on = true; if (on) { var f = function () {}; } export { f };",
    { binding: "f", to: "g" },
    /opaque code makes/,
  ],
  [
    "a function a function body assigns",
    "let f; function init() { f = () => 1; } init(); export { f };",
    { binding: "f", to: "g" },
    /function body assigns/,
  ],
  ["an invalid name", "const a = 1; export { a };", { binding: "a", to: "class" }, /not a valid binding name/],
  ["a module binding", "const a = 1; const b = 2; export { a, b };", { binding: "a", to: "b" }, /already names/],
  ["a global the module reads", "const a = 1; console.log(a);", { binding: "a", to: "console" }, /already names/],
  [
    "capture by an inner binding",
    "const a = 1; export function f() { const y = 2; return a + y; }",
    { binding: "a", to: "y" },
    /already names/,
  ],
  [
    "a class referring to itself in a shorthand property",
    "class Item { static wrap() { return { Item }; } } export { Item };",
    { binding: "Item", to: "Box" },
    /shorthand/,
  ],
  ["a shorthand property", "const a = 1; export const o = { a };", { binding: "a", to: "b" }, /shorthand/],
  ["an inline export", "export const a = 1;", { binding: "a", to: "b" }, /inline export/],
  ["an unknown binding", "const a = 1; export { a };", { binding: "z", to: "b" }, /not a module-scope declaration/],
  ["a parameter", "export function f(p) { return p; }", { binding: "p", to: "q" }, /not a module-scope declaration/],
]) {
  test("refuse renaming " + name, () => {
    const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-"));
    const entry = path.join(tmp, "entry.mjs");
    const ops = path.join(tmp, "operations.json");
    const out = path.join(tmp, "split");
    writeFileSync(entry, source);
    writeFileSync(ops, JSON.stringify([{ op: "rename", module: "entry.mjs", ...rename }]));
    const run = operations(entry, ops, out);
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.match(JSON.parse(run.stdout).reason, /^operation 1: /);
    assert.match(JSON.parse(run.stdout).reason, reason);
    assert.equal(existsSync(out), false);
  });
}

test("a stale rename cannot retarget the next accepted request", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-stale-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const kept = path.join(tmp, "kept");
  const strict = path.join(tmp, "strict");
  writeFileSync(entry, "let count = 1;\nfunction bump() { return ++count; }\nexport { count, bump };\n");
  const rename = (binding, to) => ({ op: "rename", module: "entry.mjs", binding, to });
  const first = rename("count", "temp");
  const last = rename("temp", "total");
  writeFileSync(ops, JSON.stringify([first, rename("count", "lost"), last]));
  const run = spawnSync(process.env.OPERATIONS, ["--keep-going", entry, ops, kept], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 2, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.accepted, [1, 3]);
  assert.match(verdict.refused[0].reason, /count.*names no binding/);
  writeFileSync(ops, JSON.stringify([first, last]));
  const replay = operations(entry, ops, strict);
  assert.equal(replay.status, 0, replay.stdout + replay.stderr);
  const file = path.join(kept, "entry.mjs");
  assert.deepEqual(readFileSync(file), readFileSync(path.join(strict, "entry.mjs")));
  assert.match(readFileSync(file, "utf8"), /return \+\+total;/);
  const api = await import(file);
  assert.deepEqual([api.count, api.bump(), api.count], [1, 2, 2]);
});

test("restoration and reuse without moves preserve distinct live exports", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-live-"));
  const entry = path.join(tmp, "main.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(entry, 'import { step, count, advance } from "./lib.mjs"; export { step, count, advance };');
  writeFileSync(
    path.join(tmp, "lib.mjs"),
    "const step = 3;\nlet count = 1;\nfunction advance() { count += step; }\nexport { step, count, advance };\n"
  );
  const rename = (binding, to) => ({ op: "rename", module: "lib.mjs", binding, to });
  writeFileSync(ops, JSON.stringify([rename("step", "value"), rename("value", "step"), rename("count", "value")]));
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const lib = readFileSync(path.join(out, "lib.mjs"), "utf8");
  assert.match(lib, /const step = 3;/);
  assert.match(lib, /let value = 1;/);
  assert.match(lib, /value \+= step;/);
  assert.match(lib, /value as count/);
  const api = await import(path.join(out, "main.mjs"));
  assert.deepEqual([api.step, api.count], [3, 1]);
  api.advance();
  assert.deepEqual([api.step, api.count], [3, 4]);
});

test("a second binding can reuse a released intermediate spelling", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-reuse-"));
  const entry = path.join(tmp, "main.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(entry, 'import { left, right } from "./lib.mjs"; export { left, right };');
  writeFileSync(path.join(tmp, "lib.mjs"), "const left = 2; const right = left + 5; export { left, right };");
  const move = { source: "lib.mjs", target: "values.mjs", units: [0, 1] };
  const rename = (binding, to) => ({ op: "rename", module: "values.mjs", binding, to });
  for (const taken of ["left", "tmp"]) {
    writeFileSync(ops, JSON.stringify([move, rename("left", "tmp"), rename("right", taken)]));
    const refused = operations(entry, ops, out);
    assert.equal(refused.status, 1, refused.stdout + refused.stderr);
    assert.match(JSON.parse(refused.stdout).reason, /^operation 3: .*already names/);
    assert.equal(existsSync(out), false);
  }
  writeFileSync(ops, JSON.stringify([move, rename("left", "tmp"), rename("tmp", "first"), rename("right", "tmp")]));
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "values.mjs"), "utf8"), /const tmp = first \+ 5/);
  const { left, right } = await import(path.join(out, "main.mjs"));
  assert.deepEqual([left, right], [2, 7]);
});

test("a graph module's binding renames inside an opaque body and a moved unit", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-graph-"));
  const out = path.join(tmp, "split");
  writeFileSync(path.join(tmp, "main.mjs"), 'import { load, total } from "./lib.mjs";\nexport { load, total };\n');
  writeFileSync(
    path.join(tmp, "lib.mjs"),
    "const base = 40;\nexport function total() { return base + 2; }\nexport async function load() { return base; }\n"
  );
  const ops = path.join(tmp, "operations.json");
  writeFileSync(
    ops,
    JSON.stringify([
      { op: "rename", module: "lib.mjs", binding: "base", to: "offset" },
      { source: "lib.mjs", target: "base.mjs", units: [0] },
    ])
  );
  const run = operations(path.join(tmp, "main.mjs"), ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "lib.mjs"), "utf8"), /async function load\(\) \{ return offset; \}/);
  assert.match(readFileSync(path.join(out, "base.mjs"), "utf8"), /const offset = 40;/);
  const { load, total } = await import(path.join(out, "main.mjs"));
  assert.equal(total(), 42);
  assert.equal(await load(), 40);
});

async function checkPrintedName(graph) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-throw-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(entry, 'function handler() {}\nif (handler.name !== "handler") throw 7;\nexport { handler };');
  // Renaming the binding and retaining the public export still changes
  // Function.name. Run the unsafe spelling independently of the checker.
  const unsafe = path.join(tmp, "unsafe.mjs");
  writeFileSync(
    unsafe,
    'function processItem() {} if (processItem.name !== "handler") throw 7; export { processItem as handler };'
  );
  await assert.rejects(import(unsafe), (error) => error === 7);
  const move = { source: "entry.mjs", target: "handlers.mjs", units: [0] };
  const rename = { op: "rename", module: "handlers.mjs", binding: "handler", to: "processItem" };
  // A one-move batch takes the graph route even on this import-free input.
  const first = graph ? { op: "batch", moves: [move] } : move;
  const moved = path.join(tmp, "moved");
  writeFileSync(ops, JSON.stringify([first]));
  assert.equal(operations(entry, ops, moved).status, 0);
  for (const file of [entry, path.join(moved, "entry.mjs")]) {
    assert.equal((await import(file)).handler.name, "handler");
  }
  const out = path.join(tmp, "renamed");
  writeFileSync(ops, JSON.stringify([first, rename]));
  const run = operations(entry, ops, out);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /operation 2: .*handler.*observable/);
  assert.equal(JSON.parse(run.stdout).certificateStartup, undefined);
  assert.equal(existsSync(out), false);

  // The same move and rename can publish when the function supplies its own name.
  writeFileSync(
    entry,
    'const handler = function handler() {}; if (handler.name !== "handler") throw 7; export { handler };'
  );
  const safe = path.join(tmp, "fixed");
  const accepted = operations(entry, ops, safe);
  assert.equal(accepted.status, 0, accepted.stdout + accepted.stderr);
  assert.equal(JSON.parse(accepted.stdout).certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(safe, "handlers.mjs"), "utf8"), /const processItem = function handler/);
  assert.equal((await import(path.join(safe, "entry.mjs"))).handler.name, "handler");
}

test("standalone publication checks the printed function name before startup", () => checkPrintedName(false));
test("graph publication checks the printed function name before startup", () => checkPrintedName(true));

test("an independent module can rename a value with a callable's spelling", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "same-spelling-"));
  const entry = path.join(tmp, "main.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(path.join(tmp, "value.mjs"), "const task = 7; export { task };");
  writeFileSync(
    entry,
    'import { task as value } from "./value.mjs"; function task() { return value; } export { task };'
  );
  const out = path.join(tmp, "out");
  const rename = (module) => ({ op: "rename", module, binding: "task", to: "answer" });
  writeFileSync(ops, JSON.stringify([rename("main.mjs")]));
  const refused = operations(entry, ops, out);
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /observable name/);
  assert.equal(existsSync(out), false);
  writeFileSync(ops, JSON.stringify([rename("value.mjs")]));
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "value.mjs"), "utf8"), /const answer = 7/);
  for (const file of [entry, path.join(out, "main.mjs")]) {
    const { task } = await import(file);
    assert.deepEqual([task.name, task()], ["task", 7]);
  }
});
