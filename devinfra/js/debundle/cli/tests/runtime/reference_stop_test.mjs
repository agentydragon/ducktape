import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import vm from "node:vm";

const valuesLeaf = { target: "values.mjs", importOrder: [], imports: { "entry.mjs": ["values.mjs"] } };

// The verdict's `reference`: where a run of the original stops in the
// reference world, and whether each accepted move's units run before it.
function split(files, units, layout, flags = ["--placement-only"], expectedStatus = 0) {
  return runSplit(files, units, layout, flags, expectedStatus).verdict;
}

function runSplit(files, units, layout, flags, expectedStatus = 0) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reference-stop-"));
  for (const [name, source] of Object.entries(files)) writeFileSync(path.join(root, name), source);
  const ops = path.join(root, "operations.json");
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  const run = spawnSync(process.env.DEBUNDLE, [...flags, path.join(root, "entry.mjs"), ops, path.join(root, "out")], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, expectedStatus, run.stdout + run.stderr);
  return { verdict: JSON.parse(run.stdout), root };
}

async function checkPublished({ verdict, root }, expected) {
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
  for (const dir of [root, path.join(root, "out")]) {
    const namespace = await import(pathToFileURL(path.join(dir, "entry.mjs")));
    assert.deepEqual({ ...namespace }, expected);
  }
}

// Writing an array's `length` stops the model in every world.
const truncating = {
  "entry.mjs":
    "const early = { k: 1 }; const registry = [1]; registry.length = 0;" + " export const result = [early, registry];",
};

// "first.mjs" stops the run, so both statements of the entry come after the stop.
const afterStop = (stop) => ({
  "first.mjs": stop,
  "entry.mjs":
    'import "./first.mjs"; const early = { k: 1 }; const late = { k: 2 }; export const result = [early, late];',
});
const lowered = ["--placement-only", "--lower-all"];
const afterStopLeaf = {
  target: "values.mjs",
  importOrder: [],
  imports: { "entry.mjs": ["first.mjs", "values.mjs"] },
};

test("a run that ends normally covers every move", async () => {
  const files = { "entry.mjs": "const a = [1]; const b = { k: 2 }; export const result = [a, b];" };
  const moved = runSplit(files, [1], valuesLeaf, []);
  await checkPublished(moved, { result: [[1], { k: 2 }] });
  assert.deepEqual(
    moved.verdict.guarantees.map((g) => g.coverage),
    ["covered"]
  );
});

test("the reference world runs the modeled property definition", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const record = {};
      const defined = Object.defineProperty(record, "key", { value: 42 });
      if (defined !== record || record.key !== 42) throw 0;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a model stop: a move after it is not covered", () => {
  const verdict = split(afterStop("const registry = [1]; registry.length = 0;"), [2], afterStopLeaf, lowered);
  assert.equal(verdict.reference.unansweredHostRef, undefined);
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, ordinal: verdict.reference.ordinal },
    { end: "stopped", cause: "model", ordinal: 1 }
  );
  assert.equal(verdict.guarantees[0].coverage, "after-stop");
});

test("the reference world runs locale-independent uppercase", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if ("key-a".toLocaleUpperCase() !== "KEY-A") throw 1;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world encodes URI components and throws on malformed UTF-16", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (encodeURIComponent("é /+") !== "%C3%A9%20%2F%2B") throw 1;
      let threw = false;
      try { encodeURIComponent("\\ud800"); } catch { threw = true; }
      if (!threw) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a model stop: a move before it is covered", () => {
  const verdict = split(truncating, [0], valuesLeaf);
  assert.equal(verdict.guarantees[0].coverage, "before-stop");
});

test("the reference world forwards Function.prototype.call", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      function add(first, second) { return this.start + first + second; }
      function noReceiver() { return this === undefined; }
      if (add.call({ start: 10 }, 16, 16) !== 42 || !noReceiver.call()) throw 0;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

for (const target of ["Object.prototype.hasOwnProperty", "Array.prototype.slice"]) {
  test(`a fresh ${target}.call must see a temporary Function.prototype replacement`, () => {
    const flags = ["--host-promise", "ecmascript"];
    const setup = `const marker = 1;
      const saved = ${target}.call;
      Function.prototype.call = function call() { throw 23; };`;
    const read = `const fresh = ${target}.call;`;
    const restore = "Function.prototype.call = saved;";
    const check = "if (fresh !== saved) throw 17;";
    const restored = [setup, restore, read, check].join("\n");
    const ok = runSplit({ "entry.mjs": restored }, [0], valuesLeaf, flags);
    assert.equal(ok.verdict.guarantee, "all-outcomes");
    assert.equal(ok.verdict.reference.end, "normal");
    assert.equal(ok.verdict.certificateStartup.candidateCertifiedNormal, true);
    // Keep the temporary change to Function.prototype out of the test runner.
    for (const dir of [ok.root, path.join(ok.root, "out")]) {
      const run = spawnSync(process.execPath, [path.join(dir, "entry.mjs")], { encoding: "utf8" });
      assert.ifError(run.error);
      assert.equal(run.status, 0, run.stderr);
    }
    const changed = [setup, read, restore, check].join("\n");
    assert.throws(
      () => vm.runInNewContext(changed),
      (value) => value === 17
    );
    const { verdict, root } = runSplit({ "entry.mjs": changed }, [0], valuesLeaf, flags, 1);
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reference.reason, /Function\.prototype\.call changed/);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(path.join(root, "out")), false);
  });
}

test("the reference world calls bound functions with their saved receiver and arguments", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const receiver = { start: 10 };
      function combine(first, second, third) {
        if (this !== receiver || first !== 11 || second !== 9) throw 1;
        if (third < 0) throw third;
        return this.start + first + second + third;
      }
      const bound = combine.bind(receiver, 11, 9);
      const another = combine.bind(receiver, 11, 9);
      if (typeof bound !== "function" || bound.name !== "bound combine" || bound.length !== 1) throw 2;
      if (bound === another || { bound }.bound(12) !== 42) throw 3;
      let caught = false;
      try { bound(-4); } catch (error) { caught = error === -4; }
      if (!caught || bound(13) !== 43) throw 4;
      const target = {};
      const prototype = {};
      const setPrototype = Object.setPrototypeOf.bind(null, target);
      if (setPrototype(prototype) !== target || Object.getPrototypeOf(target) !== prototype) throw 5;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world runs apply with nested host calls and typed arrays", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      function identity(value) { return value; }
      const args = {
        get length() { return Object.getPrototypeOf({}) === Object.prototype ? 1 : 0; },
        get 0() { return identity.apply(null, [42]); },
      };
      if (identity.apply(null, args) !== 42) throw 0;
      const bytes = new Uint8Array(1);
      bytes[0] = 65;
      if (String.fromCharCode.apply(null, bytes) !== "A") throw 1;
      let caught = false;
      try { identity.apply(null, { get length() { throw 2; } }); }
      catch (error) { caught = error === 2; }
      if (!caught || identity.apply(null, [99]) !== 99) throw 3;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world runs Object.assign with nested copies and setters", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const assign = Object.assign || (() => { throw 4; });
      let writes = 0;
      const target = { set first(value) { writes = value; } };
      const source = {
        get first() { return Object.assign({}, { value: 42 }).value; },
        get second() { return writes + 1; },
      };
      Object.defineProperty(source, "hidden", { value: true });
      if (assign(target, null, source) !== target) throw 0;
      if (writes !== 42 || target.second !== 43 || "hidden" in target) throw 1;
      let caught = false;
      try { Object.assign(target, { get broken() { throw 2; } }); }
      catch (error) { caught = error === 2; }
      if (!caught || Object.assign({}, { value: 3 }).value !== 3) throw 3;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world runs native Promise executors and registers reactions", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      let ran = 0;
      let react = false;
      const promise = new Promise((resolve, reject) => {
        if (typeof resolve !== "function" || typeof reject !== "function") throw 1;
        ran = 2;
        resolve(3);
      });
      const child = promise.then(() => { react = true; });
      const rejected = new Promise(() => { throw "executor rejection"; });
      const handled = rejected.catch(() => { react = true; });
      if (ran !== 2 || react || promise === child || rejected === handled) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("an unanswered lookup in a chained reaction prevents publication even with a catch", async () => {
  const files = {
    "entry.mjs": `const marker = 1;
      export const result = Promise.resolve(6).then(x => x + marker).then(x => Math.imul(x, 6)).catch(() => 0);`,
  };
  const { root, verdict } = runSplit(files, [0], valuesLeaf, ["--host-promise", "ecmascript"], 1);
  const api = await import(pathToFileURL(path.join(root, "entry.mjs")));
  assert.equal(await api.result, 42);
  assert.equal(existsSync(path.join(root, "out")), false);
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.phase, "jobs");
  assert.equal(verdict.reference.cause, "reference-world");
  assert.deepEqual(verdict.reference.unansweredHostRef, { kind: "property", receiver: "%Math%", key: "imul" });
});

test("thenable job stops on an unsupported opaque resolution", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      Promise.resolve({ then(resolve) { resolve(Promise.resolve); } });
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"], 1);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(verdict.reference.end, "stopped", JSON.stringify(verdict.reference));
  assert.equal(verdict.reference.cause, "model");
  // The synchronous operation completed before the job stopped.
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  assert.match(verdict.reference.reason, /thenable semantics/);
});

test("a named Window property promise supplies the same startup read", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if ((window.exportSource || "default") !== "default") throw 1;
      export { marker };`,
  };
  const flags = ["--host-promise", "window-startup"];
  const verdict = split(files, [0], valuesLeaf, [...flags, "--host-promise", "window-property-undefined:exportSource"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  const declined = split(files, [0], valuesLeaf, [
    "--placement-only",
    ...flags,
    "--host-promise",
    "window-property-undefined:other",
  ]);
  assert.match(declined.reference.reason, /window\.exportSource/);
});

test("a startup failure points to the original statement or individual declarator", () => {
  for (const [code, end, fragment] of [
    ["const a=1,b=missing();", "stopped", "b=missing()"],
    ["throw 42;", "threw", "throw 42;"],
  ]) {
    const files = {
      "entry.mjs": 'import "./other.mjs"; export const x=1;',
      "other.mjs": "/*🌱*/" + code,
    };
    const { verdict, root } = runSplit(
      files,
      [1],
      { target: "values.mjs", importOrder: [], imports: { "entry.mjs": ["other.mjs", "values.mjs"] } },
      [],
      1
    );
    assert.equal(verdict.reference.end, end, verdict.reason);
    assert.equal(verdict.reference.module, "other.mjs");
    assert.equal(files[verdict.reference.module].slice(...verdict.reference.range), fragment);
    assert.equal(existsSync(path.join(root, "out")), false);
  }
});

test("a host binding other than an intrinsic is declined", () => {
  const verdict = split(afterStop('console.log("x");'), [2], afterStopLeaf, lowered);
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, ordinal: verdict.reference.ordinal },
    { end: "stopped", cause: "reference-world", ordinal: 0 }
  );
  assert.equal(verdict.guarantees[0].coverage, "after-stop");
});

test("the reference world runs the shared Object calls", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (Object.getPrototypeOf({}) !== Object.prototype) throw 0;
      if (Object.getPrototypeOf([]) !== Array.prototype) throw 1;
      const prototype = {};
      const record = Object.create(prototype);
      if (Object.getPrototypeOf(record) !== prototype) throw 2;
      Object.setPrototypeOf(record, null);
      if (Object.getPrototypeOf(record) !== null) throw 3;
      Object.defineProperty(record, "key", { value: 42 });
      if (Object.getOwnPropertyDescriptor(record, "key").value !== 42) throw 4;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world enumerates modeled own properties in order", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const record = {
        get first() { delete this.removed; return 3; },
        removed: 4,
        third: 5,
      };
      Object.defineProperty(record, "hidden", { value: 42 });
      const values = Object.values(record);
      if (values.length !== 2 || values[0] !== 3 || values[1] !== 5) throw 1;
      const entries = Object.entries(record);
      if (entries.length !== 2 || entries[1][0] !== "third" || entries[1][1] !== 5) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world tests own properties without reading getters", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const hasOwn = Object.prototype.hasOwnProperty;
      const record = Object.create({ inherited: true });
      Object.defineProperty(record, "own", { get: () => { throw 0; } });
      if (!hasOwn.call(record, "own") || hasOwn.call(record, "inherited")) throw 1;
      if (!hasOwn.call("x", 0) || hasOwn.call("x", 1) || !hasOwn.call("x", "length")) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world tests supported RegExp literals", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (!/Mac|iPod|iPhone|iPad/.test("iPhone OS")) throw 1;
      if (/^Win/.test("Linux x86_64")) throw 2;
      if (!/^Win/i.test("windows")) throw 3;
      if (/^win/i.test("darwin")) throw 4;
      if (/\\bcat\\b/.test("bobcat cat_ cat2")) throw 5;
      if (!/\\bcat\\b/i.test("bobcat cat_ CAT")) throw 6;
      if (!/\\bcat\\b/.test("cat!")) throw 7;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world splits strings and invokes an inherited split hook", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const first = "a--b--c".split("--", 2);
      if (first.length !== 2 || first[0] !== "a" || first[1] !== "b") throw 1;
      const units = "🚲".split("");
      if (units.length !== 2 || units[0].charCodeAt(0) !== 0xd83d ||
          units[1].charCodeAt(0) !== 0xdeb2) throw 2;
      Object.prototype[Symbol.split] = function(input, limit) {
        return [input, limit];
      };
      const hooked = "xyz".split("y", "unchanged");
      if (hooked[0] !== "xyz" || hooked[1] !== "unchanged") throw 3;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("an untouched dependency is a stand-in the reference world does not run", () => {
  const verdict = split(
    {
      "entry.mjs": 'import { x } from "./dep.mjs"; const late = { k: 1 }; export const result = [x, late];',
      "dep.mjs": "export const x = 1;",
    },
    [1],
    { target: "values.mjs", importOrder: [], imports: { "entry.mjs": ["dep.mjs", "values.mjs"] } },
    ["--placement-only"],
    0
  );
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, module: verdict.reference.module },
    { end: "stopped", cause: "reference-world", module: "dep.mjs" }
  );
  assert.equal(verdict.reference.reason, "opaque code");
  assert.equal(verdict.guarantees[0].coverage, "after-stop");
});

// Endless loops and recursion should hit the machine bound before the default timer.
for (const [label, body] of [
  ["an endless loop", "function spin() { while (true) {} } spin();"],
  ["nested endless loops", "function spin() { while (true) { while (true) {} } } spin();"],
  ["endless recursion", "function down(n) { return down(n + 1); } down(0);"],
  ["branching recursion", "function both(n) { return both(n + 1) + both(n + 1); } both(0);"],
]) {
  test(`${label} at init stops the reference run on fuel`, () => {
    const verdict = split(
      { "entry.mjs": `const early = { k: 1 }; ${body} export const result = early;` },
      [0],
      valuesLeaf
    );
    assert.deepEqual(
      { end: verdict.reference.end, cause: verdict.reference.cause, ordinal: verdict.reference.ordinal },
      { end: "stopped", cause: "fuel", ordinal: 2 }
    );
  });
}

// A smaller wall-clock budget can interrupt a finite loop before it runs out of steps.
const nest = (n) =>
  `function heavy() { let s = 0; for (let i = 0; i < ${n}; i++) for (let j = 0; j < ${n}; j++)` +
  ` for (let k = 0; k < ${n}; k++) s += k; return s; } heavy();`;

test("a feature probe selects the observed Array.isArray function", () => {
  const source = `
    const fallback = () => false;
    function select(Array) { return Array.isArray || fallback; }
    const check = select(Array);
    if (check !== Array.isArray || !check([]) || check({ length: 0 })) throw 1;
    if (select({ isArray: undefined }) !== fallback) throw 2;
  `;
  vm.runInNewContext(source);
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("Array.isArray follows nested Proxy targets without trap lookup", () => {
  const source = `const marker = 1;
    const handler = new Proxy({}, { get() { throw "trap lookup"; } });
    function wrap(value) { return new Proxy(new Proxy(value, handler), handler); }
    if (!Array.isArray(wrap([]))) throw 1;
    if (Array.isArray(wrap({ length: 0 }))) throw 2;`;
  vm.runInNewContext(source);
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world starts dynamic imports during synchronous evaluation", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const first = import("./lazy.mjs");
      const second = import("./lazy.mjs");
      if (first === second || typeof first !== "object" || typeof second !== "object") throw 0;
      export { marker };`,
    "lazy.mjs": "throw 1;",
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference timer accepts the largest UInt32 budget and rejects overflow before evaluation", () => {
  const files = { "entry.mjs": "const marker = 1; export { marker };" };
  const flags = (ms) => ["--reference-budget-ms", String(ms)];
  for (const ms of [2 ** 32, 2 ** 32 + 1]) {
    const verdict = split(files, [0], valuesLeaf, flags(ms), 1);
    assert.match(verdict.reason, /--reference-budget-ms exceeds 4294967295/);
    assert.equal(verdict.reference, undefined);
    assert.equal(verdict.certificateStartup, undefined);
  }
  const ok = split(files, [0], valuesLeaf, flags(2 ** 32 - 1));
  assert.equal(ok.reference.end, "normal");
  assert.equal(ok.certificateStartup.candidateCertifiedNormal, true);
});

test("a finite loop nest within the budget runs to the end", () => {
  const verdict = split(
    { "entry.mjs": `const early = { k: 1 }; ${nest(20)} export const result = early;` },
    [0],
    valuesLeaf,
    []
  );
  assert.equal(verdict.reference.end, "normal");
});

test("a loop nest beyond the budget is given up", () => {
  // Keep each activation below the step bound, so a fast runner cannot
  // exhaust fuel before the timer. Nested calls borrow their caller's
  // remaining fuel without consuming its steps on return.
  const work = `function sum() { let s = 0; for (let i = 0; i < 1000; i++) s += i; return s; }
    function repeat() { for (let i = 0; i < 1000; i++) sum(); }
    function heavy() { for (let i = 0; i < 1000; i++) repeat(); } heavy();`;
  const verdict = split(
    { "entry.mjs": `const early = { k: 1 }; ${work} export const result = early;` },
    [0],
    valuesLeaf,
    ["--placement-only", "--reference-budget-ms", "300"]
  );
  const strict = split(
    { "entry.mjs": `const early = { k: 1 }; ${work} export const result = early;` },
    [0],
    valuesLeaf,
    ["--reference-budget-ms", "300"],
    1
  );
  assert.equal(strict.startupBlocker, "reference-timeout");
  assert.equal(verdict.startupBlocker, undefined);
  assert.equal(verdict.reference.end, "budget");
  assert.equal(verdict.guarantees[0].coverage, "unknown");
});

test("Proxy own descriptor queries forward without reading getters or inherited keys", () => {
  const source = `const marker = 1;
    const target = Object.create({ inherited: true });
    function read() { throw "getter"; }
    Object.defineProperty(target, "hidden", { get: read });
    const proxy = new Proxy(target, { getOwnPropertyDescriptor: null });
    const desc = Object.getOwnPropertyDescriptor(proxy, "hidden");
    if (desc.get !== read || desc.enumerable || desc.configurable) throw 1;
    if (Object.getOwnPropertyDescriptor(proxy, "inherited") !== undefined) throw 2;
    if (!proxy.hasOwnProperty("hidden") || proxy.hasOwnProperty("inherited")) throw 3;`;
  vm.runInNewContext(source);
  const flags = ["--host-promise", "ecmascript"];
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, flags);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  const custom = `const marker = 1;
    const proxy = new Proxy({ key: 1 }, { getOwnPropertyDescriptor() { return undefined; } });
    if (proxy.hasOwnProperty("key")) throw 1;`;
  vm.runInNewContext(custom);
  const stopped = split({ "entry.mjs": custom }, [0], valuesLeaf, ["--placement-only", ...flags]).reference;
  assert.equal(stopped.end, "stopped");
  assert.equal(stopped.reason, "unsupported Proxy getOwnPropertyDescriptor trap");

  // One forwarding step must not silently perform a second Proxy operation.
  const nested = `const marker = 1;
    const inner = new Proxy({ key: 1 }, {});
    const outer = new Proxy(inner, {});
    if (Object.getOwnPropertyDescriptor(outer, "key").value !== 1) throw 1;`;
  vm.runInNewContext(nested);
  const deeper = split({ "entry.mjs": nested }, [0], valuesLeaf, ["--placement-only", ...flags]).reference;
  assert.equal(deeper.end, "stopped");
  assert.equal(deeper.reason, "unsupported Proxy internal method");
});

test("Proxy key reflection forwards an inherited null trap without reading values", () => {
  const source = `const marker = 1;
    const token = Symbol("token");
    const target = { get hidden() { throw 1; }, [token]: 0, 2: 0 };
    const wrapper = new Proxy(target, Object.create({ ownKeys: null }));
    const keys = Reflect.ownKeys(wrapper);
    if (keys.length !== 3 || keys[0] !== "2" || keys[1] !== "hidden" || keys[2] !== token) throw 2;
    if (Object.getOwnPropertyNames(wrapper).length !== 2) throw 3;
    if (Object.getOwnPropertySymbols(wrapper)[0] !== token) throw 4;`;
  vm.runInNewContext(source);
  const flags = ["--host-promise", "ecmascript"];
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, flags);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  const custom = `const marker = 1;
    const proxy = new Proxy({}, { ownKeys() { return ["virtual"]; } });
    if (Reflect.ownKeys(proxy)[0] !== "virtual") throw 1;`;
  vm.runInNewContext(custom);
  const active = split({ "entry.mjs": custom }, [0], valuesLeaf, flags);
  assert.equal(active.reference.end, "normal");
  assert.equal(active.certificateStartup.candidateCertifiedNormal, true);
});

test("Proxy ownKeys lookup runs before each key snapshot", () => {
  const source = `const marker = 1;
    const token = Symbol("new");
    const target = { old: 1 };
    const sentinel = {};
    let calls = 0;
    const handler = Object.create({
      get ownKeys() {
        if (this !== handler) throw "receiver";
        calls++;
        if (calls === 1) {
          delete target.old;
          target[token] = 2;
          return null;
        }
        if (calls === 2) {
          target.next = 3;
          return undefined;
        }
        throw sentinel;
      }
    });
    const wrapper = new Proxy(target, handler);
    if (calls !== 0) throw 1;
    const first = Reflect.ownKeys(wrapper);
    if (first.length !== 1 || first[0] !== token || calls !== 1) throw 2;
    const second = Object.getOwnPropertyNames(wrapper);
    if (second.length !== 1 || second[0] !== "next" || calls !== 2) throw 3;
    let caught = false;
    try { Object.getOwnPropertySymbols(wrapper); } catch (error) { caught = error === sentinel; }
    if (!caught || calls !== 3) throw 4;`;
  vm.runInNewContext(`"use strict";\n${source}`);
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("reentrant Proxy reads see a trap deleted during lookup", () => {
  const source = `const marker = 1;
    let trace = "";
    const handler = {
      get get() {
        trace += "lookup ";
        delete this.get;
        const nested = wrapper.answer;
        trace += "resume ";
        return function (target, key, receiver) {
          if (this !== handler || key !== "answer" || receiver !== wrapper) throw 1;
          trace += "trap ";
          return nested + 1;
        };
      }
    };
    const wrapper = new Proxy({
      get answer() {
        if (this !== wrapper) throw 2;
        trace += "forward ";
        return 41;
      }
    }, handler);
    if (wrapper.answer !== 42 || trace !== "lookup forward resume trap ") throw 3;
    if (wrapper.answer !== 41 || trace !== "lookup forward resume trap forward ") throw 4;`;
  vm.runInNewContext(`"use strict";\n${source}`);
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a set trap can report success for an absent key after lookup freezes the target", () => {
  const source = `const marker = 1;
    const target = { fixed: 1 };
    let calls = 0;
    const wrapper = new Proxy(target, {
      get set() {
        Object.freeze(target);
        return function () { calls++; return true; };
      }
    });
    wrapper.absent = 2;
    if (calls !== 1 || target.absent !== undefined) throw 1;
    let rejected = false;
    try { wrapper.fixed = 2; } catch (error) { rejected = typeof error === "object"; }
    if (!rejected || calls !== 2 || target.fixed !== 1) throw 2;`;
  vm.runInNewContext(`"use strict";\n${source}`);
  const flags = ["--host-promise", "ecmascript", "--host-promise", "native-object-freeze"];
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, flags);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world runs shared primitive calls", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const text = "😀Chrome";
      if (text.indexOf("Chrome") !== 2 || !text.includes("rome") || text.startsWith("Chrome")) throw 1;
      if (Math.floor(2.5) !== 2) throw 2;
      const clz32 = Math.clz32;
      if (!clz32 || clz32 !== Math.clz32) throw 3;
      if (clz32(1) !== 31 || clz32() !== 32) throw 4;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the ambient String and a primitive constructor alias cannot be compared as distinct objects", async () => {
  for (const condition of ["alias === saved", "alias.fromCharCode === saved.fromCharCode"]) {
    const source = `const saved = String;
      const alias = "".constructor;
      if (${condition}) throw "same intrinsic";
      export { saved };`;
    const { verdict, root } = runSplit({ "entry.mjs": source }, [0], valuesLeaf, ["--host-promise", "ecmascript"], 1);
    await assert.rejects(import(pathToFileURL(path.join(root, "entry.mjs"))), (value) => value === "same intrinsic");
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reference.reason, /primitive String constructor identity/);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(path.join(root, "out")), false);
  }
});

test("string searches use UTF-16 positions through primitive method dispatch", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const text = "a😀a";
      if (!text.startsWith("😀", 1.5) || !text.endsWith("😀", 3)) throw 1;
      if (text.includes("😀", 2) || text.indexOf("a", 1) !== 3) throw 2;
      if (!text.endsWith("a") || text.endsWith("a", 0)) throw 3;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, []);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

for (const [label, body] of [
  ["a RegExp query", '"abc".endsWith(/c/);'],
  ["an object position", '"abc".indexOf("a", { valueOf() { return 1; } });'],
  ["a prototype replacement", 'String.prototype.endsWith = () => false; "abc".endsWith("c");'],
]) {
  test(`string search cannot assume intrinsic behavior with ${label}`, () => {
    const files = { "entry.mjs": `const marker = 1; ${body} export { marker };` };
    const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"], 1);
    assert.equal(verdict.reference.end, "stopped", JSON.stringify(verdict));
    assert.equal(verdict.certificateStartup, undefined);
  });
}

test("the reference world recognizes Array.prototype.at in a feature probe", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (!Array.prototype.at) throw 1;
      Object.defineProperty(Array.prototype, "at", { value: undefined });
      if (Array.prototype.at) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

const enumerateKeys = `
  function namesOf(set) {
    let names = "";
    for (const key in set) names += key;
    return names;
  }
`;

test("Set.prototype reflection cannot certify the model's declaration order", () => {
  const check = 'if (Object.getOwnPropertyNames(Set.prototype)[1] !== "add") throw 42;';
  const enumerate = `
    Object.defineProperty(Set.prototype, "add", { enumerable: true });
    Object.defineProperty(Set.prototype, "has", { enumerable: true });
    ${enumerateKeys}
    if (namesOf(new Set()) !== "addhas") throw 42;
  `;
  for (const source of [check, enumerate]) {
    assert.throws(
      () => vm.runInNewContext(source),
      (error) => error === 42
    );
  }
  for (const body of [
    check,
    enumerate,
    "Reflect.ownKeys(Object.getPrototypeOf(new Set()));",
    "Object.getOwnPropertySymbols(Set.prototype);",
    "Object.getOwnPropertyNames(new Proxy(Set.prototype, {}));",
    "Object.getOwnPropertyDescriptors(Set.prototype);",
  ]) {
    const files = { "entry.mjs": `const marker = 1; ${body} export { marker };` };
    const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"], 1);
    assert.equal(verdict.reference.end, "stopped", body);
    assert.equal(verdict.reference.reason, "Set.prototype own-key order is not modeled", body);
    assert.equal(verdict.certificateStartup, undefined);
  }
});

test("known key order on Set instances and explicit proxy traps remains observable", () => {
  const source = `
    const set = new Set();
    set.z = 1;
    set.a = 2;
    const own = Object.getOwnPropertyNames(set);
    if (own.length !== 2 || own[0] !== "z" || own[1] !== "a") throw 1;
    ${enumerateKeys}
    if (namesOf(set) !== "za") throw 2;
    if (Object.getOwnPropertyDescriptor(Set.prototype, "add").value !== set.add) throw 3;
    const proxy = new Proxy(Set.prototype, { ownKeys() { return ["has", "add"]; } });
    const trapped = Reflect.ownKeys(proxy);
    if (trapped.length !== 2 || trapped[0] !== "has" || trapped[1] !== "add") throw 4;
  `;
  vm.runInNewContext(source);
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("Set.add stores object identities and a saved method survives replacement", () => {
  const source = `
    const set = new Set();
    const first = {};
    const twin = {};
    const saved = Set.prototype.add;
    if (typeof saved !== "function" || set.add !== saved || set.add(first) !== set) throw 1;
    first.changed = true;
    if (set.add(first) !== set || !set.has(first) || set.has(twin) || set.size !== 1) throw 2;
    Set.prototype.add = Set.prototype.has;
    if (set.add(twin) !== false || set.size !== 1) throw 3;
    set.insert = saved;
    if (set.insert(twin) !== set || set.size !== 2 || !set.has(twin)) throw 4;
    let caught = false;
    try { ({ add: saved }).add(first); } catch { caught = true; }
    if (!caught) throw 5;
  `;
  vm.runInNewContext(source);
  const verdict = split({ "entry.mjs": source }, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world visits Set entries added by a callback", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const set = new Set([4, 6]);
      const receiver = {};
      let seen = "";
      set.forEach(function(value, key, collection) {
        if (this !== receiver || value !== key || collection !== set) throw 1;
        seen += value;
        if (value === 4) set.add(8);
      }, receiver);
      if (seen !== "468") throw 2;
      let caught = false;
      try { set.forEach(() => { throw 3; }); }
      catch (error) { caught = error === 3; }
      if (!caught) throw 4;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world reads the messages of distinct Error objects", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const first = Error("first");
      const other = Error("second");
      const duplicate = Error("first");
      if (typeof first !== "object" || first === duplicate || !first) throw 1;
      if (first.message !== "first" || other.message !== "second" || duplicate.message !== "first") throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world pushes multiple values onto an array", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const array = [5];
      if (array.push(6, 7) !== 3 || array[1] !== 6 || array[2] !== 7) throw 1;
      if (array.push() !== 3 || array.length !== 3) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world sorts distinct own string keys in UTF-16 order", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const first = { name: "😀" }, second = { name: "\uE000" }, third = { name: "a" };
      const records = [second, first, third];
      const sorted = records.sort((left, right) => left.name > right.name ? 1 : -1);
      if (sorted !== records || records[0] !== third || records[1] !== first || records[2] !== second) throw 1;
      export { marker };`,
  };
  const args = ["--host-promise", "ecmascript"];
  const verdict = split(files, [0], valuesLeaf, args);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  files["entry.mjs"] = files["entry.mjs"].replace('"a"', '"😀"');
  const repeated = split(files, [0], valuesLeaf, ["--placement-only", ...args]);
  assert.equal(repeated.reference.end, "stopped");
  assert.match(repeated.reference.reason, /comparison keys are repeated/);
});

test("the reference world flattens nested arrays to the requested depth", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const input = [1, [2, [3]], 4];
      const oneLevel = input.flat();
      if (oneLevel.length !== 4 || oneLevel[0] !== 1 || oneLevel[1] !== 2 ||
          oneLevel[2][0] !== 3 || oneLevel[3] !== 4) throw 1;
      const twoLevels = input.flat(2);
      if (twoLevels.length !== 4 || twoLevels[0] !== 1 || twoLevels[1] !== 2 ||
          twoLevels[2] !== 3 || twoLevels[3] !== 4) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world declines a nonintrinsic Array.flat constructor", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const receiver = [42];
      receiver.constructor = 0;
      receiver.flat();
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"], 1);
  assert.equal(verdict.reference.end, "stopped", JSON.stringify(verdict.reference));
  assert.equal(verdict.reference.cause, "reference-world");
  assert.match(verdict.reference.reason, /unsupported Array\.flat receiver or species/);
});

test("the ecmascript promise supplies only selected Math members", () => {
  const run = (body, status) =>
    split(
      { "entry.mjs": `const marker = 1; ${body} export { marker };` },
      [0],
      valuesLeaf,
      ["--host-promise", "ecmascript"],
      status
    ).reference;
  assert.equal(run('if (Math.min("2", true) !== 1 || Math.max(null, "3") !== 3) throw 0;', 0).end, "normal");
  for (const key of ["imul", "trunc"]) {
    const reference = run(`Math.${key}(2.5, 3);`, 1);
    assert.equal(reference.end, "stopped");
    assert.deepEqual(reference.unansweredHostRef, { kind: "property", receiver: "%Math%", key });
    assert.equal(reference.reason, `unsupported host reference %Math%.${key}`);
  }
});

test("Proxy construction leaves ordinary and proxied handlers untouched", () => {
  const construct = (handler) => `const marker = 1;
    const handler = ${handler};
    void new Proxy({}, handler);`;
  const ordinary = construct('{ get get() { throw "early lookup"; } }');
  const proxied = construct('new Proxy({}, { get() { throw "early lookup"; } })');
  // Neither construction should inspect the handler's properties.
  for (const source of [ordinary, proxied]) vm.runInNewContext(source);
  const run = (source) =>
    split({ "entry.mjs": source }, [0], valuesLeaf, ["--placement-only", "--host-promise", "ecmascript"]).reference;
  assert.equal(run(ordinary).end, "normal");
  assert.equal(run(proxied).end, "normal");
});

test("the stock CLI uses only the selected startup type observations", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (typeof Object !== "function" || typeof Object.is !== "function") throw 0;
      if (typeof Symbol !== "function" || typeof Symbol.for !== "function") throw 1;
      if (typeof Number !== "function" || typeof Math.abs !== "function" || typeof Math.floor !== "function") throw 2;
      if (typeof BigInt !== "function") throw 3;
      if (typeof document !== "object") throw 4;
      export { marker };`,
  };
  const language = ["--host-promise", "ecmascript"];
  assert.match(split(files, [0], valuesLeaf).reference.reason, /typeof Object/);
  assert.match(split(files, [0], valuesLeaf, ["--placement-only", ...language]).reference.reason, /typeof document/);
  assert.equal(
    split(files, [0], valuesLeaf, [...language, "--host-promise", "window-startup"]).reference.end,
    "normal"
  );
});

test("the reference world uses SameValueZero and indexed reads for Array.includes", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (![0/0].includes(0/0) || ![0].includes(-0) || ![,].includes(undefined)) throw 1;
      const input = [0, 0];
      Object.defineProperty(input, "0", { get() { input[1] = 42; return 0; } });
      if (!input.includes(42) || input.includes(10)) throw 2;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world executes the modeled integer typed arrays", async () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const words = new Int32Array([4294967295, 1]);
      const bytes = new Uint8Array(words.buffer);
      bytes[4] = 9;
      if (words[0] !== -1 || words[1] !== 9 || words.length !== 2) throw 0;
      export { marker };`,
  };
  const missing = runSplit(files, [0], valuesLeaf, [], 1);
  assert.match(missing.verdict.reference.reason, /Int32Array/);
  assert.equal(existsSync(path.join(missing.root, "out")), false);

  const config = path.join(process.env.TEST_TMPDIR, "standalone.json");
  writeFileSync(config, JSON.stringify({ profile: "standalone-ecmascript", version: 1 }));
  for (const flags of [
    ["--host-promise", "ecmascript"],
    ["--deployment", config],
  ]) {
    await checkPublished(runSplit(files, [0], valuesLeaf, flags), { marker: 1 });
  }
});

test("the reference world concatenates sparse arrays and spreadable objects", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const left = [, 2];
      const right = { length: 2, get 0() { return 3; }, [Symbol.isConcatSpreadable]: true };
      const result = left.concat(right, 4);
      if (result.length !== 5 || 0 in result || result[1] !== 2 ||
          result[2] !== 3 || 3 in result || result[4] !== 4) throw 1;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the reference world handles nested array callbacks and thrown callbacks", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      const input = [2, , 4];
      const result = input.map(function (value, index, array) {
        if (array !== input) throw 1;
        return [value, index].reduce((sum, item) => sum + item, this.base);
      }, { base: 10 });
      if (result.length !== 3 || 1 in result || result[0] !== 12 || result[2] !== 16) throw 2;
      let caught = false;
      try { [1].forEach(() => { throw 3; }); }
      catch (error) { caught = error === 3; }
      if (!caught || [1, 2].filter(value => value > 1)[0] !== 2) throw 4;
      export { marker };`,
  };
  const verdict = split(files, [0], valuesLeaf, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("the optional require premise supplies only the ambient typeof observation", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (typeof require !== "undefined") throw 0;
      export { marker };`,
  };
  const flag = ["--host-promise", "typeof-require-undefined"];
  const baseline = split(files, [0], valuesLeaf, ["--placement-only", "--host-promise", "ecmascript"]);
  assert.match(baseline.reference.reason, /typeof require/);
  const promised = split(files, [0], valuesLeaf, flag);
  assert.equal(promised.reference.end, "normal", JSON.stringify(promised.reference));
  assert.deepEqual(
    promised.hostPromises.map(({ id }) => id),
    ["typeof-require-undefined"]
  );
});

test("named typeof promises supply observations for each selected binding", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      if (typeof deploymentFlag !== "undefined") throw 0;
      if (typeof loaderHook !== "undefined") throw 1;
      export { marker };`,
  };
  const first = ["--host-promise", "typeof-undefined:deploymentFlag"];
  const second = ["--host-promise", "typeof-undefined:loaderHook"];
  assert.match(split(files, [0], valuesLeaf).reference.reason, /typeof deploymentFlag/);
  assert.match(split(files, [0], valuesLeaf, ["--placement-only", ...first]).reference.reason, /typeof loaderHook/);
  const promised = split(files, [0], valuesLeaf, [...first, ...second]);
  assert.equal(promised.reference.end, "normal", JSON.stringify(promised.reference));
  assert.deepEqual(
    promised.hostPromises.map(({ id }) => id),
    ["typeof-undefined:deploymentFlag", "typeof-undefined:loaderHook"]
  );
});

test("the Window DOMException observation supports derived class heritage", () => {
  const files = {
    "entry.mjs": `const marker = 1;
      class AbortError extends DOMException {}
      const prototype = DOMException.prototype;
      if (window.DOMException.prototype !== prototype ||
          Object.getPrototypeOf(AbortError).prototype !== prototype ||
          Object.getPrototypeOf(AbortError.prototype) !== prototype ||
          prototype.constructor.prototype !== prototype ||
          Object.getPrototypeOf(prototype) !== Error.prototype) throw 1;
      export { marker };`,
  };
  const standard = ["--host-promise", "ecmascript"];
  const verdict = split(files, [0], valuesLeaf, [...standard, "--host-promise", "window-startup"]);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(split(files, [0], valuesLeaf, ["--placement-only", ...standard]).reference.reason, /DOMException/);
});
