import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { debundle, runDebundle } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "rename_binding");

function operations(entry, ops, out, flags = []) {
  const run = runDebundle([...flags, entry, ops, out]);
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

test("operation logs refuse --renames", () => {
  const out = path.join(process.env.TEST_TMPDIR, "renames-without-spec");
  const run = operations(path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out, ["--renames=on"]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /requires --spec-config/);
  assert.equal(existsSync(out), false);
});

test("moving a factory respells its nested capture and preserves its result", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "nested-capture-"));
  const entry = path.join(root, "entry.mjs");
  const reference = path.join(root, "respelled.mjs");
  const ops = path.join(root, "operations.json");
  const out = path.join(root, "out");
  const target = "sub/factory.mjs";
  const source = (name) =>
    `const ${name} = 7; function make() { return function () { return ${name}; }; } export const read = make();`;
  writeFileSync(entry, source("seed"));
  writeFileSync(reference, source("initial"));
  writeFileSync(
    ops,
    JSON.stringify([
      { source: "entry.mjs", target, units: [0, 1], importOrder: [], imports: { "entry.mjs": [target] } },
      { op: "rename", module: target, binding: "seed", to: "initial" },
    ])
  );
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", target]);
  const { read: expected } = await import(reference);
  const { read } = await import(path.join(out, "entry.mjs"));
  assert.equal(expected(), 7);
  assert.equal(read(), expected());
  assert.equal(Function.prototype.toString.call(read), Function.prototype.toString.call(expected));
});

test("moving and renaming an initializer preserves the first throw in another deployment", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-reply-"));
  const entry = path.join(root, "entry.mjs");
  const early = path.join(root, "early.mjs");
  const low = path.join(root, "low.mjs");
  const high = path.join(root, "high.mjs");
  const config = path.join(root, "deployment.json");
  writeFileSync(low, "globalThis.devicePixelRatio = 1;");
  writeFileSync(high, "globalThis.devicePixelRatio = 2;");
  const deployment = (devicePixelRatio) => JSON.stringify({ version: 1, profile: "window", devicePixelRatio });
  writeFileSync(config, deployment(1));
  const flags = ["--deployment", config];
  const log = path.join(root, "operations.json");
  const read = "function read(name) { if (devicePixelRatio === 2) throw { name }; return name; }";
  const first = 'const a = read("first");';
  const second = 'const b = read("second");';
  writeFileSync(entry, [read, first, second, "export { a, b };"].join("\n"));
  writeFileSync(early, [read, second, first, "export { a, b };"].join("\n"));

  const move = {
    source: "entry.mjs",
    target: "worker.mjs",
    units: [0, 1, 2],
    importOrder: [],
    imports: { "entry.mjs": ["worker.mjs"] },
  };
  const rename = { op: "rename", module: "worker.mjs", binding: "b", to: "later" };
  const out = path.join(root, "out");
  writeFileSync(log, JSON.stringify([move, rename]));
  const run = operations(entry, log, out, flags);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(verdict.certificateStartup.world, "deployment");
  assert.match(readFileSync(path.join(out, "worker.mjs"), "utf8"), /const later =/);
  const normal = { output: "", exports: { a: "first", b: "second" } };
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file, low), normal);
    assert.deepEqual(observeModule(file, high), { output: "", error: "first" });
  }

  // Moving just read and b would run the second call first. The deployment
  // used to certify startup cannot distinguish that order by its results.
  assert.deepEqual(observeModule(early, low), normal);
  assert.deepEqual(observeModule(early, high), { output: "", error: "second" });
  const refused = path.join(root, "refused");
  writeFileSync(log, JSON.stringify([{ ...move, units: [0, 2] }, rename]));
  const bad = operations(entry, log, refused, flags);
  assert.equal(bad.status, 1, bad.stdout + bad.stderr);
  assert.ok(JSON.parse(bad.stdout).refusal.scheduleFailure, JSON.parse(bad.stdout).reason);
  assert.equal(existsSync(refused), false);

  // The other deployment is also executable in CoreJS, but its source
  // throws, so even the order-preserving move must not publish a tree.
  writeFileSync(config, deployment(2));
  writeFileSync(log, JSON.stringify([move, rename]));
  const throwing = operations(entry, log, refused, flags);
  assert.equal(throwing.status, 1, throwing.stdout + throwing.stderr);
  assert.equal(JSON.parse(throwing.stdout).reference.end, "threw");
  assert.equal(existsSync(refused), false);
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

test("renamed functions and classes show the new name", () => {
  const named = path.join(import.meta.dirname, "../../fixtures", "rename_named");
  const out = path.join(process.env.TEST_TMPDIR, "rename-named");
  const run = operations(path.join(named, "entry.mjs"), path.join(named, "operations.json"), out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "box.mjs"), "utf8"), /class Box \{/);
  assert.deepEqual(observeModule(path.join(named, "consumer.mjs")), { output: "a B c d 4 4 6\n", exports: {} });
  copyFileSync(path.join(named, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), {
    output: "twice Box makeBox readBox 4 4 6\n",
    exports: {},
  });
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
  const move = {
    source: "entry.mjs",
    target: "worker.mjs",
    units: [0],
    importOrder: [],
    imports: { "entry.mjs": ["worker.mjs"] },
  };
  const rename = { op: "rename", module: "worker.mjs", binding: "handler", to: "processItem" };
  // The proof compares both programs under one display table. Node uses
  // each file's actual spelling, while the string literal stays unchanged.
  assert.deepEqual(await observe(entry), ["handler", true]);
  assert.deepEqual(await split("moved", [move]), ["handler", true]);
  assert.deepEqual(await split("renamed", [move, rename]), ["processItem", false]);
});

test("a retained batch rename reaches the host and public callback-name export", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-retained-reply-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(
    entry,
    "export let live = false; export let callbackName = '';\n" +
      "function read(next) { callbackName = read.name; live = next; return localLater; let localLater = false; }\n" +
      "const savedRegister = register; const spare = 1; const result = savedRegister(read);\n" +
      "export const seen = live; export const observed = live; const ignored = observe(live);\n" +
      "if (result) live; else throw 'false reply';\n"
  );
  writeFileSync(
    ops,
    JSON.stringify([
      {
        op: "batch",
        imports: { "entry.mjs": ["callback.mjs", "saved.mjs"] },
        moves: [
          { source: "entry.mjs", target: "callback.mjs", units: [0, 1, 2], importOrder: [] },
          { source: "entry.mjs", target: "saved.mjs", units: [3], importOrder: [] },
        ],
      },
      { op: "rename", module: "callback.mjs", binding: "read", to: "reader" },
    ])
  );
  const strictOut = path.join(tmp, "strict-out");
  const strict = operations(entry, ops, strictOut);
  assert.equal(strict.status, 1, strict.stdout + strict.stderr);
  const refusal = JSON.parse(strict.stdout);
  assert.equal(refusal.status, "rejected");
  assert.equal(refusal.mode, "certified_startup");
  assert.equal(refusal.reason, "reference startup stopped at schedule position 3: unsupported host reference register");
  assert.deepEqual(refusal.reference.unansweredHostRef, { kind: "binding", name: "register" });
  assert.equal(refusal.certificateStartup, undefined);
  assert.equal(existsSync(strictOut), false);
});

test("a renamed callback in a local registrar receives certified startup and live exports", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-local-registrar-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    "export let live = false; export let callbackName = '';\n" +
      "function read(next) { callbackName = read.name; live = next; }\n" +
      "function register(callback) { callback(true); return true; }\n" +
      "const savedRegister = register; const spare = 1; const result = savedRegister(read);\n" +
      "export const seen = live; export const observed = live;\n" +
      "if (result) live; else throw 'false reply';\n"
  );
  writeFileSync(
    ops,
    JSON.stringify([
      {
        op: "batch",
        imports: { "entry.mjs": ["callback.mjs", "saved.mjs"] },
        moves: [
          { source: "entry.mjs", target: "callback.mjs", units: [0, 1, 2], importOrder: [] },
          { source: "entry.mjs", target: "saved.mjs", units: [3, 4], importOrder: [] },
        ],
      },
      { op: "rename", module: "callback.mjs", binding: "read", to: "reader" },
    ])
  );
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["callback.mjs", "entry.mjs", "saved.mjs"]);
  const api = await import(path.join(out, "entry.mjs"));
  assert.deepEqual(
    { live: api.live, callbackName: api.callbackName, seen: api.seen, observed: api.observed },
    { live: true, callbackName: "reader", seen: true, observed: true }
  );
});

test("an equivalent split retains a renamed live export for later callback writes", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-configured-registrar-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    "let live = false;\n" +
      "function read(next) { live = next; return snapshot; }\n" +
      "register(read); let snapshot = live;\n" +
      "export { live, read as callback, snapshot };\n"
  );
  writeFileSync(
    ops,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "callback.mjs",
        units: [0, 1, 2, 3],
        importOrder: [],
        imports: { "entry.mjs": ["callback.mjs"] },
      },
      { op: "rename", module: "callback.mjs", binding: "live", to: "active" },
    ])
  );
  const run = operations(entry, ops, out, ["--equivalence-only"]);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "equivalence_only");
  assert.equal(verdict.guarantee, "all_outcomes");
  const emitted = ["callback.mjs", "entry.mjs"]
    .map((module) => readFileSync(path.join(out, module), "utf8"))
    .join("\n");
  assert.match(emitted, /active = next/);
  assert.match(emitted, /active as live/);

  const nodeScript = `
    import assert from "node:assert/strict";
    const history = [];
    globalThis.register = (callback) => {
      history.push("register:" + callback.name);
      try {
        callback(true);
      } catch (error) {
        assert.equal(error.name, "ReferenceError");
        assert.match(error.message, /snapshot/);
        history.push("callback-threw");
      }
    };
    const api = await import(process.argv[1]);
    assert.equal(api.callback.name, "read");
    assert.equal(api.live, true);
    assert.equal(api.snapshot, true);
    const returned = api.callback(false);
    assert.equal(returned, true);
    assert.equal(api.live, false);
    assert.equal(api.snapshot, true);
    console.log(JSON.stringify({ history, returned, live: api.live, snapshot: api.snapshot }));
  `;
  const observed = spawnSync(
    process.execPath,
    ["--input-type=module", "-e", nodeScript, pathToFileURL(path.join(out, "entry.mjs")).href],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(observed.error);
  assert.equal(observed.status, 0, observed.stdout + observed.stderr);
  assert.deepEqual(JSON.parse(observed.stdout), {
    history: ["register:read", "callback-threw"],
    returned: true,
    live: false,
    snapshot: true,
  });
});

test("a moved writer updates its renamed live export before throwing", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-throwing-writer-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    "let flag = false;\n" +
      "let spare = false;\n" +
      'function commit() { flag = true; throw "written"; }\n' +
      "export { flag as selected, spare as backup, commit };\n"
  );
  writeFileSync(
    ops,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "cells.mjs",
        units: [0, 1, 2],
        importOrder: [],
        imports: { "entry.mjs": ["cells.mjs"] },
      },
      { op: "rename", module: "cells.mjs", binding: "flag", to: "changed" },
    ])
  );
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "cells.mjs"), "utf8"), /changed = true/);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(api.commit.name, "commit");
    assert.equal(api.selected, false);
    assert.throws(
      () => api.commit(),
      (reason) => reason === "written"
    );
    assert.equal(api.selected, true);
    assert.equal(api.backup, false);
  }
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
    const move = {
      source: "entry.mjs",
      target: "types.mjs",
      units: [0, 1],
      importOrder: [],
      imports: { "entry.mjs": ["types.mjs"] },
    };
    writeFileSync(ops, JSON.stringify([move, ...renames]));
    const run = operations(entry, ops, out);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    assert.equal(JSON.parse(run.stdout).certificateStartup.candidateCertifiedNormal, true);
    if (renames.length) {
      const types = readFileSync(path.join(out, "types.mjs"), "utf8");
      assert.match(types, /const Box = class /);
      assert.match(types, /const Alias = class Fixed /);
    }
    return names(path.join(out, "entry.mjs"));
  };
  const rename = (binding, to) => ({ op: "rename", module: "types.mjs", binding, to });
  assert.deepEqual(await names(entry), ["Item", "Fixed"]);
  assert.deepEqual(await split("moved", []), ["Item", "Fixed"]);
  assert.deepEqual(await split("renamed", [rename("Item", "Box"), rename("Other", "Alias")]), ["Box", "Fixed"]);
});

test("a renamed class respells the references its body makes to itself", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-class-self-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  // `same`'s parameter shadows the class's own name, so its references keep the old spelling.
  writeFileSync(
    entry,
    "class B {\n" +
      "  static of(v) { return new B(v); }\n" +
      "  constructor(v) { this.v = v; }\n" +
      "  same(B) { return B; }\n" +
      "  local({ values: [, ...B] = [] }) { return { B }; }\n" +
      "  fallback({ values: [item = B] }) { return item; }\n" +
      "  next() { return B.of(this.v + 1); }\n" +
      "}\n" +
      "export { B };\n"
  );
  writeFileSync(
    ops,
    JSON.stringify([
      { op: "rename", module: "entry.mjs", binding: "B", to: "Box" },
      { source: "entry.mjs", target: "box.mjs", units: [0], importOrder: [], imports: { "entry.mjs": ["box.mjs"] } },
    ])
  );
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const box = readFileSync(path.join(out, "box.mjs"), "utf8");
  assert.match(box, /return new Box\(v\);/);
  assert.match(box, /same\(B\) \{ return B; \}/);
  assert.match(box, /return Box\.of\(this\.v \+ 1\);/);
  const { B } = await import(path.join(out, "entry.mjs"));
  assert.deepEqual([B.name, B.of(1).next().v, B.of(1).same(7)], ["Box", 2, 7]);
  assert.deepEqual(B.of(1).local({ values: [0, 7] }), { B: [7] });
  assert.equal(B.of(1).fallback({ values: [] }), B);
});

test("a destructuring default infers the module target name rather than the property key", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-default-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(
    entry,
    "let task;\nfunction init(opts) { ({ run: task = () => 7 } = opts); }\nexport { task, init };\n"
  );
  const move = {
    source: "entry.mjs",
    target: "worker.mjs",
    units: [0, 1],
    importOrder: [],
    imports: { "entry.mjs": ["worker.mjs"] },
  };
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
    const move = {
      source: "entry.mjs",
      target: "worker.mjs",
      units: [0, 1, 2],
      importOrder: [],
      imports: { "entry.mjs": ["worker.mjs"] },
    };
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
    "a function read by a default before a shadowing parameter is initialized",
    "function f(a = f, y = 1) { return a; } export { f };",
    { binding: "f", to: "y" },
    /already names/,
  ],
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

function catchRename(source) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-catch-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ op: "rename", module: "entry.mjs", binding: "x", to: "y" }]));
  return { entry, ops, out: path.join(tmp, "out") };
}

for (const body of [
  "var x = 5;",
  "{ var x = 5; }",
  "var { value: [x] } = { value: [5] };",
  "var { values: [, x = 5] = [] } = {};",
  "var { skip, ...x } = { keep: 5 };",
  "for (var x in { key: 1 }) {}",
  "for (var [x] of [[5]]) {}",
]) {
  for (const mode of ["--equivalence-only", "--placement-only"]) {
    test(`${mode} refuses a rename that redirects a catch write: ${body}`, async () => {
      const { entry, ops, out } = catchRename(`try { throw 4; } catch (x) { ${body} } export { x };`);
      assert.equal((await import(entry)).x, undefined);
      const verdict = debundle([mode, entry, ops, out], 1);
      assert.match(verdict.reason, /catch parameter/);
    });
  }
}

for (const [source, expected] of [
  ["try { throw 4; } catch (x) { var x; x = 5; } export { x };", undefined],
  ["var x = 7; try { throw 4; } catch (x) { function f() { var x = 5; return x; } f(); } export { x };", 7],
]) {
  test(`rename preserves independent catch and module writes: ${source}`, async () => {
    const { entry, ops, out } = catchRename(source);
    debundle(["--equivalence-only", entry, ops, out]);
    const file = path.join(out, "entry.mjs");
    assert.match(readFileSync(file, "utf8"), /y as x/);
    assert.equal((await import(file)).x, expected);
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
  const verdict = debundle(["--keep-going", entry, ops, kept], 2);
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

test("a second binding can reuse released original and intermediate spellings", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-reuse-"));
  const entry = path.join(tmp, "main.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  writeFileSync(entry, 'import { left, right } from "./lib.mjs"; export { left, right };');
  writeFileSync(path.join(tmp, "lib.mjs"), "const left = 2; const right = left + 5; export { left, right };");
  const move = {
    source: "lib.mjs",
    target: "values.mjs",
    units: [0, 1],
    importOrder: [],
    imports: { "lib.mjs": ["values.mjs"], "main.mjs": ["lib.mjs"] },
  };
  const rename = (binding, to) => ({ op: "rename", module: "values.mjs", binding, to });
  const released = [move, rename("left", "tmp"), rename("right", "left")];
  for (const requests of [
    [move, rename("left", "tmp"), rename("right", "tmp")],
    [...released, rename("tmp", "left")], // restore onto the new owner
    [...released, rename("tmp", "right")], // close a cycle
  ]) {
    writeFileSync(ops, JSON.stringify(requests));
    const refused = operations(entry, ops, out);
    assert.equal(refused.status, 1, refused.stdout + refused.stderr);
    assert.match(JSON.parse(refused.stdout).reason, new RegExp(`^operation ${requests.length}: .*already names`));
    assert.equal(existsSync(out), false);
  }
  const reused = path.join(tmp, "reused");
  writeFileSync(ops, JSON.stringify(released));
  const accepted = operations(entry, ops, reused);
  assert.equal(accepted.status, 0, accepted.stdout + accepted.stderr);
  const api = await import(path.join(reused, "main.mjs"));
  assert.deepEqual([api.left, api.right], [2, 7]);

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
      {
        source: "lib.mjs",
        target: "base.mjs",
        units: [0],
        importOrder: [],
        imports: { "lib.mjs": ["base.mjs"], "main.mjs": ["lib.mjs"] },
      },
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

for (const route of ["rename", "batch", "selector", "window"]) {
  for (const trigger of ["printed", "original", "neither"]) {
    test(`strict startup uses accepted names: ${route} throws on ${trigger}`, async () => {
      const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "startup-name-"));
      const entry = path.join(root, "entry.mjs");
      const control = path.join(root, "control.mjs");
      const out = path.join(root, "out");
      const source = (name) =>
        `function ${name}() {} if (${name}.name === "${trigger}") throw "observed"; export { ${name} as api };`;
      writeFileSync(entry, source("original"));
      writeFileSync(control, source("printed"));
      async function observe(file) {
        try {
          return (await import(file)).api.name;
        } catch (error) {
          assert.equal(error, "observed");
          return "threw";
        }
      }
      assert.equal(await observe(entry), trigger === "original" ? "threw" : "original");
      const expected = await observe(control);
      assert.equal(expected, trigger === "printed" ? "threw" : "printed");
      const log = path.join(root, "operations.json");
      const target = "piece.mjs";
      const requests = [];
      if (route === "batch") {
        requests.push({
          op: "batch",
          moves: [{ source: "entry.mjs", target, units: [0], importOrder: [] }],
          imports: { "entry.mjs": [target] },
        });
      }
      requests.push({
        op: "rename",
        module: route === "batch" ? target : "entry.mjs",
        binding: "original",
        to: "printed",
      });
      writeFileSync(log, JSON.stringify(requests));
      let args = [entry, log, out];
      if (route === "selector" || route === "window") {
        const config = path.join(root, "config.yaml");
        const modules = path.join(root, "modules");
        mkdirSync(modules);
        writeFileSync(
          config,
          "main_chunk_id: main\ninputs: {root: ., js_list_path: js-files.txt}\nchunks:\n  main:\n    unassigned_mode: {kind: inline_in_entry}\n    import_order: [piece]\n    imports: [{module: piece}]\n"
        );
        writeFileSync(
          path.join(modules, "piece.yaml"),
          "imports: []\nmembers:\n  - name: printed\n    selector: {binding: {name: original, kind: function_declaration}}\n"
        );
        args = [
          "--renames=on",
          "--spec-config",
          config,
          "--modules-root",
          modules,
          "--chunk",
          "main=entry.mjs",
          entry,
          out,
        ];
      }
      const previewArgs = ["--placement-only", ...args];
      if (route === "window") {
        const deployment = path.join(root, "deployment.json");
        writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup: {} }));
        args.unshift("--deployment", deployment);
      }
      const run = runDebundle(args);
      const verdict = JSON.parse(run.stdout);
      assert.equal(run.status, expected === "threw" ? 1 : 0, run.stdout);
      if (expected === "threw") {
        assert.equal(verdict.reference.end, "threw");
        assert.equal(verdict.certificateStartup, undefined);
        assert.equal(existsSync(out), false);
        const preview = debundle(previewArgs);
        assert.equal(preview.certificateStartup, undefined);
      } else {
        assert.equal(verdict.reference.end, "normal");
        assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
        if (route === "window") assert.equal(verdict.certificateStartup.candidateReplayMatched, true);
      }
      assert.equal(await observe(path.join(out, "entry.mjs")), expected);
    });
  }
}

test("a refused display never reaches a dependency's startup check", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "startup-accepted-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, 'import { api } from "./dep.mjs"; export { api };');
  writeFileSync(
    path.join(root, "dep.mjs"),
    'function original() {} if (original.name !== "printed") throw "observed"; export { original as api };'
  );
  const rename = (binding, to) => ({ op: "rename", module: "dep.mjs", binding, to });
  writeFileSync(
    log,
    JSON.stringify([rename("original", "middle"), rename("original", "dropped"), rename("middle", "printed")])
  );
  const verdict = debundle(["--keep-going", entry, log, out], 2);
  assert.deepEqual(verdict.accepted, [1, 3]);
  assert.equal(verdict.refused[0].operation, 2);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal((await import(path.join(out, "entry.mjs"))).api.name, "printed");
});
