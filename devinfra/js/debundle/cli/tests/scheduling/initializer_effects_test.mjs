// Each host keeps the standard global bindings. It makes one evaluator step
// observable, so moving the initializer ahead of the hook reverses two events.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import vm from "node:vm";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

function selectorSpec(
  source,
  { name = "early", bindings = [], sourceMatches = [], imports = [], host, deploymentConfig, expectedExit = 1 } = {}
) {
  return runSelectorSpec({
    source,
    owners: [{ name, bindings, sourceMatches, imports }],
    host,
    deploymentConfig,
    expectedExit,
  });
}

const enumInitializer = 'var Kind = (e => (e.enumMember = "hook", e))(Kind || {});';
const printHook = "globalThis.hook = (...args) => console.log(...args);";
const installEnumSetter = 'Object.defineProperty(Object.prototype, "enumMember", { set(v) { hook(v); } });';
const callBefore = 'hook("before");';

const cases = [
  ["an enum IIFE writing its fresh object's first field", installEnumSetter, enumInitializer, "Kind"],
  [
    "a class heritage call",
    'globalThis.parentClass = () => { console.log("hook"); return class {}; };',
    "class Derived extends parentClass() {}",
    "Derived",
  ],
  [
    "a computed class member key",
    'globalThis.key = { toString() { console.log("hook"); return "method"; } };',
    "class Table { [key]() {} }",
    "Table",
  ],
  [
    "an array literal spreading a fresh array",
    `const original = Array.prototype[Symbol.iterator];
     Array.prototype[Symbol.iterator] = function () {
       if (this.length === 1 && this[0] === "media") console.log("hook");
       return original.call(this);
     };`,
    'const media = [...["media"]];',
    "media",
  ],
  [
    "a for-in table copying values of inherited enumerable keys",
    'Object.defineProperty(Object.prototype, "extraShortcut", { enumerable: true, get() { console.log("hook"); return 1; } });',
    "const shortcuts = (() => { const keys = { save: 1 }; const values = []; for (const key in keys) values.push(keys[key]); return values; })();",
    "shortcuts",
  ],
  [
    "the intrinsic Map constructor consuming entries",
    `const original = Map.prototype.set;
     Map.prototype.set = function (k, v) {
       if (k === "shade") console.log("hook");
       return original.call(this, k, v);
     };`,
    'const colors = new Map([["shade", 1]]);',
    "colors",
  ],
];

function checkReordering({
  source,
  candidate,
  setup,
  bindings = [],
  sourceMatches = [],
  imports = [],
  host = { builtins: ["ecmascript"] },
  deploymentConfig,
}) {
  const { entry } = selectorSpec(source, { bindings, sourceMatches, imports, host, deploymentConfig });
  const dir = path.dirname(entry);
  const reordered = path.join(dir, "reordered.mjs");
  const hostFile = path.join(dir, "host.mjs");
  writeFileSync(hostFile, [printHook, setup].join("\n"));
  writeFileSync(reordered, candidate);
  return {
    before: observeModule(entry, hostFile),
    after: observeModule(reordered, hostFile),
  };
}

for (const [name, setup, init, binding] of cases) {
  test(`refuse moving ${name} past an observable call`, () => {
    const result = checkReordering({
      source: [callBefore, init].join("\n"),
      candidate: [init, callBefore].join("\n"),
      setup,
      bindings: [binding],
    });
    assert.deepEqual(result.before, { output: "before\nhook\n", exports: {} });
    assert.deepEqual(result.after, { output: "hook\nbefore\n", exports: {} });
  });
}

test("a Map adder can observe an initializer advanced over its constructor", () => {
  const expose = "globalThis.readPredicate = () => predicate;";
  const map = 'var shortcuts = new Map([["shortcut", "KeyS"]]);';
  const predicate = "var predicate = (value) => value > 0;";
  const result = checkReordering({
    source: [expose, map, predicate].join("\n"),
    candidate: [expose, predicate, map].join("\n"),
    setup: `const set = Map.prototype.set;
      Map.prototype.set = function (key, value) {
        if (key === "shortcut" && value === "KeyS") {
          console.log(typeof globalThis.readPredicate());
          throw new RangeError("Map initializer");
        }
        return set.call(this, key, value);
      };`,
    bindings: ["predicate"],
    sourceMatches: [{ match: "globalThis.readPredicate = () => predicate;", claimStatement: true }],
  });
  assert.deepEqual(result.before, { output: "undefined\n", error: "RangeError" });
  assert.deepEqual(result.after, { output: "function\n", error: "RangeError" });
});

test("a Worker type probe can observe an initializer advanced before it", () => {
  const expose = "globalThis.readCache = () => cache;";
  const probe = 'var hasWorker = typeof Worker < "u";';
  const initialize = "var cache = null;";
  const result = checkReordering({
    source: [expose, probe, initialize].join("\n"),
    candidate: [expose, initialize, probe].join("\n"),
    setup: `Object.defineProperty(globalThis, "Worker", {
      configurable: true,
      get() {
        console.log(globalThis.readCache() === null ? "null" : "undefined");
        throw new RangeError("Worker probe");
      },
    });`,
    bindings: ["cache"],
    sourceMatches: [{ match: "globalThis.readCache = () => cache;", claimStatement: true }],
  });
  assert.deepEqual(result.before, { output: "undefined\n", error: "RangeError" });
  assert.deepEqual(result.after, { output: "null\n", error: "RangeError" });
});

test("a temporary inherited setter intercepts a callback despite absence before and after", () => {
  const source = `
    const alias = Object.getPrototypeOf(globalThis);
    let captured;
    Object.defineProperty(alias, "saveItem", { configurable: true, set(fn) { captured = fn; } });
    globalThis.saveItem = () => 42;
    delete alias.saveItem;
    captured();
  `;
  const context = vm.createContext(vm.constants.DONT_CONTEXTIFY);
  assert.equal("saveItem" in context, false);
  assert.equal(vm.runInContext(source, context), 42);
  assert.equal("saveItem" in context, false);

  // Knowing the global object does not describe its prototype.
  for (const builtins of [["ecmascript"], ["ecmascript", "window"]]) {
    const { verdict } = selectorSpec(source, {
      name: "prototype",
      bindings: ["alias"],
      host: { builtins },
    });
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, "the prototype of a primitive or a host value");
  }
});

test("public-field installation must precede an observable record initializer", async (t) => {
  // Esbuild's public-field helper performs the presence test before writing.
  // A proxy in the constructor's prototype chain can observe it.
  const prefix = (key) => [
    `function publicField(target, key, value) {
      if (key in target) {
        Object.defineProperty(target, key, { enumerable: true, configurable: true, writable: true, value });
      } else {
        target[key] = value;
      }
      return value;
    }`,
    "class Fonts {}",
    `globalThis.${key} = () => codes;`,
  ];
  const install = 'publicField(Fonts, "_initialized", false);';
  const record = 'var codes = { A: "KeyA" };';
  const ordered = (key) => [...prefix(key), install, record].join("\n");
  const owners = (key) => [
    {
      name: "fields",
      bindings: ["publicField", "Fonts", "codes"],
      sourceMatches: [
        { match: `globalThis.${key} = () => codes;`, claimStatement: true },
        { match: 'publicField(Fonts, "_initialized", false);', claimStatement: true },
      ],
    },
  ];
  const readCodes = ordered("readCodes");
  for (const [host, deploymentConfig, reason] of [
    [{ builtins: ["ecmascript"] }, undefined, "an object is written to a property of host value globalThis"],
    [
      { builtins: ["ecmascript", "window"] },
      { version: 1, profile: "window" },
      "an object is written to a property of host value window",
    ],
  ]) {
    const { verdict } = runSelectorSpec({
      source: readCodes,
      owners: owners("readCodes"),
      host,
      deploymentConfig,
      expectedExit: 1,
    });
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, reason);
  }

  const { entry, out, verdict } = runSelectorSpec({
    source: ordered("__readCodes"),
    owners: owners("__readCodes"),
    host: { builtins: ["ecmascript"] },
    flags: ["--reference-fresh-global", "__readCodes"],
  });
  assert.deepEqual(verdict.referenceFreshGlobals, ["__readCodes"]);
  assert.ok(readFileSync(path.join(out, "main/fields.mjs")).length);
  const emitted = path.join(out, "entry.mjs");
  await t.test("the original and certified split install a live callback in a fresh realm", () => {
    // Use a new process for each entry so neither can reuse the other's callback.
    const check = `
      import assert from "node:assert/strict";
      import { pathToFileURL } from "node:url";
      assert.equal("__readCodes" in globalThis, false);
      await import(pathToFileURL(process.argv[1]));
      const read = globalThis.__readCodes;
      const codes = read();
      assert.equal(codes.A, "KeyA");
      codes.A = "edited";
      assert.equal(globalThis.__readCodes, read);
      assert.equal(globalThis.__readCodes(), codes);
      assert.equal(read().A, "edited");
    `;
    for (const file of [entry, emitted]) {
      execFileSync(process.execPath, ["--input-type=module", "-e", check, file]);
    }
  });

  await t.test("the prototype trap sees the uninitialized record unless the move runs it early", () => {
    const dir = path.dirname(entry);
    const reordered = path.join(dir, "reordered.mjs");
    const host = path.join(dir, "host.mjs");
    writeFileSync(reordered, [...prefix("__readCodes"), record, install].join("\n"));
    writeFileSync(
      host,
      `Object.setPrototypeOf(Function.prototype, new Proxy(Object.prototype, {
        has(target, key) {
          if (key !== "_initialized") return Reflect.has(target, key);
          console.log(globalThis.__readCodes()?.A ?? "unset");
          throw new RangeError("static field probe");
        },
      }));`
    );

    const before = { output: "unset\n", error: "RangeError" };
    assert.deepEqual(observeModule(entry, host), before);
    assert.deepEqual(observeModule(emitted, host), before);
    assert.deepEqual(observeModule(reordered, host), { output: "KeyA\n", error: "RangeError" });
  });
});

test("clipboard probing can observe a later numeric initializer", () => {
  const observer = "globalThis.readEpsilon = () => epsilon;";
  const probe = 'var clipboardWrites = "clipboard" in navigator && "write" in navigator.clipboard;';
  const initializer = "var epsilon = 0.000001;";
  const result = checkReordering({
    source: [observer, probe, initializer].join("\n"),
    candidate: [observer, initializer, probe].join("\n"),
    setup: `Object.defineProperty(navigator, "clipboard", {
      get() {
        console.log(globalThis.readEpsilon() ?? "unset");
        throw new RangeError("clipboard probe");
      },
    });`,
    bindings: ["epsilon"],
    sourceMatches: [{ match: "globalThis.readEpsilon = () => epsilon;", claimStatement: true }],
    host: { builtins: ["ecmascript", "window"] },
    deploymentConfig: { version: 1, profile: "window" },
  });
  assert.deepEqual(result.before, { output: "unset\n", error: "RangeError" });
  assert.deepEqual(result.after, { output: "0.000001\n", error: "RangeError" });
});

test("an empty WeakMap iterable still reads the adder before the following initializer", () => {
  const expose = "globalThis.readSize = () => getSize;";
  const cache = "var paths = new WeakMap([]);";
  const size = "var getSize = (points) => points.length;";
  const result = checkReordering({
    source: [expose, cache, size].join("\n"),
    candidate: [expose, size, cache].join("\n"),
    setup: `const set = WeakMap.prototype.set;
      Object.defineProperty(WeakMap.prototype, "set", {
        configurable: true,
        get() {
          if (typeof globalThis.readSize === "function") {
            console.log(typeof globalThis.readSize());
            throw new RangeError("WeakMap adder");
          }
          return set;
        },
      });`,
    bindings: ["getSize"],
    sourceMatches: [{ match: "globalThis.readSize = () => getSize;", claimStatement: true }],
  });
  assert.deepEqual(result.before, { output: "undefined\n", error: "RangeError" });
  assert.deepEqual(result.after, { output: "function\n", error: "RangeError" });
});

test("assigning a method to a fresh function can observe a later initializer", () => {
  const expose = "globalThis.readFormatter = () => format;";
  const make = `function throttle(callback) {
    const wrapped = () => callback();
    wrapped.flush = () => callback();
    return wrapped;
  }`;
  const initialize = "var render = throttle(() => 1);";
  const formatter = "var format = (value) => value;";
  const result = checkReordering({
    source: [expose, make, initialize, formatter].join("\n"),
    candidate: [expose, make, formatter, initialize].join("\n"),
    setup: `Object.defineProperty(Function.prototype, "flush", {
      configurable: true,
      set() {
        console.log(typeof globalThis.readFormatter());
        throw new RangeError("flush setter");
      },
    });`,
    bindings: ["format"],
    sourceMatches: [{ match: "globalThis.readFormatter = () => format;", claimStatement: true }],
  });
  assert.deepEqual(result.before, { output: "undefined\n", error: "RangeError" });
  assert.deepEqual(result.after, { output: "function\n", error: "RangeError" });
});

test("each fresh enum key can encounter its own inherited descriptor", () => {
  const init = 'var Kind = (e => (e.first = "own", e.second = "hook", e))(Kind || {});';
  const result = checkReordering({
    source: [callBefore, init].join("\n"),
    candidate: [init, callBefore].join("\n"),
    setup: 'Object.defineProperty(Object.prototype, "second", { set(v) { hook(v); } });',
    bindings: ["Kind"],
  });
  assert.deepEqual(result.before, { output: "before\nhook\n", exports: {} });
  assert.deepEqual(result.after, { output: "hook\nbefore\n", exports: {} });
});

test("refuse advancing an enum IIFE that writes an inherited read-only property", () => {
  const result = checkReordering({
    source: [callBefore, enumInitializer].join("\n"),
    candidate: [enumInitializer, callBefore].join("\n"),
    setup: 'Object.defineProperty(Object.prototype, "enumMember", { value: "read-only" });',
    bindings: ["Kind"],
  });
  assert.deepEqual(result.before, { output: "before\n", error: "TypeError" });
  assert.deepEqual(result.after, { output: "", error: "TypeError" });
});

test("refuse advancing an enum IIFE that reuses a truthy var binding", () => {
  const existing = "Kind = { set enumMember(value) { hook(value); } };";
  const result = checkReordering({
    source: [existing, callBefore, enumInitializer].join("\n"),
    candidate: [existing, enumInitializer, callBefore].join("\n"),
    bindings: ["Kind"],
    sourceMatches: [{ match: "Kind = { set enumMember(value) { hook(value); } };", claimStatement: true }],
  });
  assert.deepEqual(result.before, { output: "before\nhook\n", exports: {} });
  assert.deepEqual(result.after, { output: "hook\nbefore\n", exports: {} });
});

test("refuse advancing an enum IIFE ahead of a bundle write to Object.prototype", () => {
  const observeOwn = 'hook(Object.hasOwn(Kind, "enumMember"));';
  const result = checkReordering({
    source: [installEnumSetter, callBefore, enumInitializer, observeOwn].join("\n"),
    candidate: [enumInitializer, installEnumSetter, callBefore, observeOwn].join("\n"),
    bindings: ["Kind"],
  });
  assert.deepEqual(result.before, { output: "before\nhook\nfalse\n", exports: {} });
  assert.deepEqual(result.after, { output: "before\ntrue\n", exports: {} });
});

const numericInit = 'var Kind = (r => (r[(r.high = 4.5)] = "high", r))(Kind || {});';

test("a reverse setter observes the completed forward write", () => {
  const result = checkReordering({
    source: [callBefore, numericInit].join("\n"),
    candidate: [numericInit, callBefore].join("\n"),
    setup: 'Object.defineProperty(Object.prototype, "4.5", { set(name) { console.log(name, this[name]); } });',
    bindings: ["Kind"],
  });
  assert.deepEqual(result.before, { output: "before\nhigh 4.5\n", exports: {} });
  assert.deepEqual(result.after, { output: "high 4.5\nbefore\n", exports: {} });
});

test("a read-only forward key throws before the reverse write", () => {
  const result = checkReordering({
    source: [callBefore, numericInit].join("\n"),
    candidate: [numericInit, callBefore].join("\n"),
    setup: 'Object.defineProperty(Object.prototype, "high", { value: 1 });',
    bindings: ["Kind"],
  });
  assert.deepEqual(result.before, { output: "before\n", error: "TypeError" });
  assert.deepEqual(result.after, { output: "", error: "TypeError" });
});

test("a numeric enum requires a fresh receiver", () => {
  const existing = 'Kind = { set "4.5"(name) { hook(name, this[name]); } };';
  const result = checkReordering({
    source: [existing, callBefore, numericInit].join("\n"),
    candidate: [existing, numericInit, callBefore].join("\n"),
    bindings: ["Kind"],
    sourceMatches: [{ match: 'Kind = { set "4.5"(name) { hook(name, this[name]); } };', claimStatement: true }],
  });
  assert.deepEqual(result.before, { output: "before\nhigh 4.5\n", exports: {} });
  assert.deepEqual(result.after, { output: "high 4.5\nbefore\n", exports: {} });
});

for (const [name, assignments] of [
  ["repeated numeric value", 'r[(r.low = 4)] = "low", r[(r.high = 4.0)] = "high"'],
  ["static key colliding with a reverse key", 'r["4"] = "old", r[(r.high = 4)] = "high"'],
  ["different reverse label", 'r[(r.high = 4)] = "other"'],
]) {
  test(`refuse an ordinary enum with ${name}`, () => {
    const init = `var Kind = (r => (${assignments}, r))(Kind || {});`;
    checkReordering({
      source: [callBefore, init].join("\n"),
      candidate: [init, callBefore].join("\n"),
      bindings: ["Kind"],
    });
  });
}

test("standard built-ins do not protect the enum cell from an earlier write", () => {
  const existing = "Kind = { set first(value) { hook(value); } };";
  const init = 'var Kind = (e => (e.first = "own", e.second = "two", e.third = "three", e))(Kind || {});';
  const result = checkReordering({
    source: [existing, callBefore, init].join("\n"),
    candidate: [existing, init, callBefore].join("\n"),
    bindings: ["Kind"],
    sourceMatches: [{ match: "Kind = { set first(value) { hook(value); } };", claimStatement: true }],
  });
  assert.deepEqual(result.before, { output: "before\nown\n", exports: {} });
  assert.deepEqual(result.after, { output: "own\nbefore\n", exports: {} });
});

test("an immediate hook callback can observe the TDZ before a dense spread", () => {
  const call = "hook(() => copy);";
  const declarations = 'const values = ["x"]; const copy = [...values];';
  const result = checkReordering({
    source: [call, declarations].join("\n"),
    candidate: [declarations, call].join("\n"),
    setup: "globalThis.hook = read => console.log(read()[0]);",
    bindings: ["values", "copy"],
  });
  assert.deepEqual(result.before, { output: "", error: "ReferenceError" });
  assert.deepEqual(result.after, { output: "x\n", exports: {} });
});

test("a saved array iterator reads live values and stays exhausted", () => {
  const source = `const items = ["a", "b"];
    const values = Array.prototype[Symbol.iterator];
    const cursor = values.call(items);
    const first = cursor.next().value;
    items[1] = "changed";
    const second = cursor.next().value;
    const done = cursor.next().done;
    items[2] = "later";
    const stillDone = cursor.next().done;
    if (first !== "a" || second !== "changed" || !done || !stillDone) throw 1;
    export { first, second, done, stillDone };`;
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [{ name: "items", bindings: ["items"] }],
    host: { builtins: ["ecmascript", "window"] },
    deploymentConfig: { version: 1, profile: "window" },
  });
  assert.equal(verdict.reference.world, "deployment");
  assert.equal(verdict.certificateStartup.world, "deployment");
  const expected = { output: "", exports: { first: "a", second: "changed", done: true, stillDone: true } };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
});

test("a materialized array iterator cannot silently skip a getter", () => {
  const source = `const items = ["a"];
    const cursor = Array.prototype[Symbol.iterator].call(items);
    Object.defineProperty(items, "0", { get() { throw new RangeError(); } });
    cursor.next();`;
  const { entry, verdict } = runSelectorSpec({
    source,
    owners: [{ name: "items", bindings: ["items"] }],
    host: { builtins: ["ecmascript", "window"] },
    deploymentConfig: { version: 1, profile: "window" },
    expectedExit: 1,
  });
  assert.equal(verdict.reference.reason, "Array iterator needs an own data element");
  assert.deepEqual(observeModule(entry), { output: "", error: "RangeError" });
});

test("extract a dense extension table spread with the iterator patch still ahead of it", () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "array_spread");
  const entry = path.join(fixture, "entry.mjs");
  const source = readFileSync(entry, "utf8");
  const owners = [
    { name: "extensions", bindings: ["extensions"] },
    {
      name: "iterator",
      bindings: ["iterations", "original"],
      sourceMatches: [
        {
          match:
            "Array.prototype[Symbol.iterator] = function () { if (this === extensions) iterations++; return original.call(this); };",
          claimStatement: true,
        },
      ],
      imports: ["extensions"],
    },
    { name: "formats", bindings: ["formats"], imports: ["extensions", "iterator"] },
  ];
  const missing = runSelectorSpec({
    source,
    owners,
    host: { builtins: [] },
    expectedExit: 1,
  });
  assert.equal(missing.verdict.guarantee, "all_outcomes");
  assert.equal(missing.verdict.reference.reason, "unsupported host reference Array");

  const accepted = runSelectorSpec({ source, owners, host: { builtins: ["ecmascript"] } });
  const verdict = accepted.verdict;
  assert.deepEqual(verdict.modules.toSorted(), [
    "entry.mjs",
    "main/extensions.mjs",
    "main/formats.mjs",
    "main/iterator.mjs",
  ]);
  const before = observeModule(entry);
  assert.deepEqual(before, {
    output: "",
    exports: { iterations: 1, formats: ["png", "jpeg", "avif"] },
  });
  assert.deepEqual(observeModule(path.join(accepted.out, "entry.mjs")), before);
  const advanced = runSelectorSpec({
    source,
    owners: owners.map((owner) => (owner.name === "formats" ? { ...owner, imports: ["extensions"] } : owner)),
    host: { builtins: ["ecmascript"] },
    entryImports: ["formats", "iterator", "extensions"],
    importOrder: ["formats", "iterator", "extensions"],
    expectedExit: 1,
  });
  assert.ok(advanced.verdict.refusal.scheduleFailure, advanced.verdict.reason);
});

test("an inert function declaration preserves facts for a later own member read", () => {
  const source = [
    'const settings = { audio: { extension: "audio.webm" } };',
    "function identity(value) { return value; }",
    '["retained"];',
    'const formats = ["mp3", settings.audio.extension];',
    "export { formats, identity };",
  ].join("\n");
  const { entry, out } = runSelectorSpec({
    source,
    owners: [{ name: "formats", bindings: ["settings", "formats"] }],
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
});

test("an array expression that writes a nested member cannot be crossed by its read", () => {
  const producer = 'const settings = { audio: { extension: "before" } };';
  const mutation = '[settings.audio.extension = "after"];';
  const read = "const formats = [settings.audio.extension];";
  const visible = "export { formats };";
  const result = checkReordering({
    source: [producer, mutation, read, visible].join("\n"),
    candidate: [producer, read, mutation, visible].join("\n"),
    bindings: ["settings", "formats"],
    host: { builtins: [] },
  });
  assert.deepEqual(result.before, { output: "", exports: { formats: ["after"] } });
  assert.deepEqual(result.after, { output: "", exports: { formats: ["before"] } });
});

for (const [name, mutation] of [
  [
    "Array.prototype iterator",
    `const original = Array.prototype[Symbol.iterator];
    Array.prototype[Symbol.iterator] = function () {
      return this === extensions ? original.call(["other"]) : original.call(this);
    };`,
  ],
  [
    "array iterator next",
    `const cursorProto = Object.getPrototypeOf([][Symbol.iterator]());
    const original = cursorProto.next;
    cursorProto.next = function () {
      const step = original.call(this);
      if (step.value === "example-format") step.value = "other";
      return step;
    };`,
  ],
  ["aliased index assignment", 'const alias = extensions; alias[0] = "other";'],
  ["intervening index assignment", 'extensions[0] = "other";'],
  ["indirect array mutation", `function mutate(xs) { xs[0] = "other"; } mutate(extensions);`],
  ["intervening index accessor", `Object.defineProperty(extensions, "0", { get() { return "other"; } });`],
]) {
  test(`refuse advancing a dense spread across an ${name} change`, () => {
    const array = 'const extensions = ["example-format"];';
    const spread = "const formats = [...extensions];";
    const visible = "export { formats };";
    const source = [array, mutation, spread, visible].join("\n");
    const candidate = [array, spread, mutation, visible].join("\n");
    const result = checkReordering({ source, candidate, bindings: ["extensions", "formats"] });
    assert.deepEqual(result.before, { output: "", exports: { formats: ["other"] } });
    assert.deepEqual(result.after, { output: "", exports: { formats: ["example-format"] } });
  });
}

test("a valueOf write is observable even when multiplication gives the same number", () => {
  const prefix = "let seen = 0; const spacing = { valueOf() { seen++; return 3; } };";
  const observe = "export const snapshot = seen;";
  const scale = "export const threshold = 2 * spacing;";
  const { before, after } = checkReordering({
    source: [prefix, observe, scale].join("\n"),
    candidate: [prefix, scale, observe].join("\n"),
    bindings: ["seen", "snapshot", "threshold"],
    imports: [{ chunk: "main" }],
  });
  assert.deepEqual(before.exports, { snapshot: 0, threshold: 6 });
  assert.deepEqual(after.exports, { snapshot: 1, threshold: 6 });
});
