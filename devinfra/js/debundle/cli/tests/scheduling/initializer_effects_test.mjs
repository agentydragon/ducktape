// Each host keeps the standard global bindings. It makes one evaluator step
// observable, so moving the initializer ahead of the hook reverses two events.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import vm from "node:vm";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import {
  movedLeaf,
  certify,
  certifyEquivalence,
  certifyMove,
  previewAfterRefusal,
  refuseStagedSchedule,
  stageMove,
  strictRefusal,
} from "../../check_move.mjs";

const earlyLeaf = { target: "early.mjs", importOrder: [], imports: { "entry.mjs": ["early.mjs"] } };
const prototypeLeaf = { target: "prototype.mjs", importOrder: [], imports: { "entry.mjs": ["prototype.mjs"] } };
const fieldsLeaf = { target: "fields.mjs", importOrder: [], imports: { "entry.mjs": ["fields.mjs"] } };

function windowFlags(out) {
  const file = out + "-window.json";
  writeFileSync(file, JSON.stringify({ version: 1, profile: "window" }));
  return ["--deployment", file];
}

const enumInitializer = 'var Kind = (e => (e.enumMember = "hook", e))(Kind || {});';
const printHook = "globalThis.hook = (...args) => console.log(...args);";
const installEnumSetter = 'Object.defineProperty(Object.prototype, "enumMember", { set(v) { hook(v); } });';
const callBefore = 'hook("before");';

const cases = [
  ["an enum IIFE writing its fresh object's first field", installEnumSetter, enumInitializer],
  [
    "a class heritage call",
    'globalThis.parentClass = () => { console.log("hook"); return class {}; };',
    "class Derived extends parentClass() {}",
  ],
  [
    "a computed class member key",
    'globalThis.key = { toString() { console.log("hook"); return "method"; } };',
    "class Table { [key]() {} }",
  ],
  [
    "an array literal spreading a fresh array",
    `const original = Array.prototype[Symbol.iterator];
     Array.prototype[Symbol.iterator] = function () {
       if (this.length === 1 && this[0] === "media") console.log("hook");
       return original.call(this);
     };`,
    'const media = [...["media"]];',
  ],
  [
    "a for-in table copying values of inherited enumerable keys",
    'Object.defineProperty(Object.prototype, "extraShortcut", { enumerable: true, get() { console.log("hook"); return 1; } });',
    "const shortcuts = (() => { const keys = { save: 1 }; const values = []; for (const key in keys) values.push(keys[key]); return values; })();",
  ],
  [
    "the intrinsic Map constructor consuming entries",
    `const original = Map.prototype.set;
     Map.prototype.set = function (k, v) {
       if (k === "shade") console.log("hook");
       return original.call(this, k, v);
     };`,
    'const colors = new Map([["shade", 1]]);',
  ],
];

function checkReordering({ source, candidate, setup, units, promises = ["ecmascript"] }) {
  const { entry, operation, out } = stageMove(source, units, earlyLeaf);
  const dir = path.dirname(entry);
  const reordered = path.join(dir, "reordered.mjs");
  const host = path.join(dir, "host.mjs");
  writeFileSync(host, [printHook, setup].join("\n"));
  writeFileSync(reordered, candidate);
  const verdict = refuseStagedSchedule([...promises.flatMap((id) => ["--host-promise", id]), entry, operation, out]);
  return {
    before: observeModule(entry, host),
    after: observeModule(reordered, host),
    verdict,
  };
}

for (const [name, setup, init] of cases) {
  test(`refuse moving ${name} past an observable call`, () => {
    const result = checkReordering({
      source: [callBefore, init].join("\n"),
      candidate: [init, callBefore].join("\n"),
      setup,
      units: [1],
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
    units: [0, 2],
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
    units: [0, 2],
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

  const { entry, operation, out } = stageMove(source, [0], prototypeLeaf);
  const refused = strictRefusal(["--host-promise", "ecmascript", entry, operation, out]);
  assert.equal(refused.guarantee, "all-outcomes");
  assert.equal(refused.reference.end, "stopped");
  assert.equal(refused.reference.reason, "unsupported host reference globalThis");

  // A Window identity answers the binding lookup but cannot describe its prototype.
  const window = strictRefusal([
    "--host-promise",
    "ecmascript",
    "--host-promise",
    "window-startup",
    entry,
    operation,
    out,
  ]);
  assert.equal(window.guarantee, "all-outcomes");
  assert.equal(window.reference.end, "stopped");
  assert.equal(window.reference.reason, "the prototype of a primitive or a host value");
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
  const units = [0, 1, 2, 3, 4];
  const flags = ["--host-promise", "ecmascript"];
  const legacy = stageMove(ordered("readCodes"), units, fieldsLeaf);
  for (const [extra, reason] of [
    [[], "unsupported host reference globalThis"],
    [windowFlags(legacy.out), "an object is written to a property of host value window"],
  ]) {
    const refused = strictRefusal([...extra, ...flags, legacy.entry, legacy.operation, legacy.out]);
    assert.equal(refused.guarantee, "all-outcomes");
    assert.equal(refused.reference.end, "stopped");
    assert.equal(refused.reference.reason, reason);
  }

  const fresh = [...flags, "--reference-fresh-global", "__readCodes"];
  const { entry, operation, out } = stageMove(ordered("__readCodes"), units, fieldsLeaf);
  const verdict = certify(entry, operation, out, fresh);
  assert.deepEqual(verdict.referenceFreshGlobals, ["__readCodes"]);
  assert.ok(readFileSync(path.join(out, "fields.mjs")).length);
  const emitted = path.join(out, "entry.mjs");

  const dir = path.dirname(entry);
  const early = path.join(dir, "early.json");
  writeFileSync(
    early,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "fields.mjs",
        units: [0, 1, 2, 4],
        importOrder: [],
        imports: { "entry.mjs": ["fields.mjs"] },
      },
    ])
  );
  refuseStagedSchedule([...fresh, entry, early, path.join(dir, "early")]);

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
    units: [0, 2],
    promises: ["ecmascript", "window-startup"],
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
    units: [0, 2],
    promises: ["ecmascript", "native-array-iteration"],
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
    units: [0, 3],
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
    units: [1],
  });
  assert.deepEqual(result.before, { output: "before\nhook\n", exports: {} });
  assert.deepEqual(result.after, { output: "hook\nbefore\n", exports: {} });
});

test("refuse advancing an enum IIFE that writes an inherited read-only property", () => {
  const result = checkReordering({
    source: [callBefore, enumInitializer].join("\n"),
    candidate: [enumInitializer, callBefore].join("\n"),
    setup: 'Object.defineProperty(Object.prototype, "enumMember", { value: "read-only" });',
    units: [1],
  });
  assert.deepEqual(result.before, { output: "before\n", error: "TypeError" });
  assert.deepEqual(result.after, { output: "", error: "TypeError" });
  assert.deepEqual(
    result.verdict.refusal.scheduleFailure.movedUnits.map(({ id }) => id),
    [1]
  );
});

test("refuse advancing an enum IIFE that reuses a truthy var binding", () => {
  const existing = "Kind = { set enumMember(value) { hook(value); } };";
  const result = checkReordering({
    source: [existing, callBefore, enumInitializer].join("\n"),
    candidate: [existing, enumInitializer, callBefore].join("\n"),
    units: [0, 2],
  });
  assert.deepEqual(result.before, { output: "before\nhook\n", exports: {} });
  assert.deepEqual(result.after, { output: "hook\nbefore\n", exports: {} });
  assert.deepEqual(
    result.verdict.refusal.scheduleFailure.movedUnits.map(({ id }) => id),
    [2]
  );
});

test("refuse advancing an enum IIFE ahead of a bundle write to Object.prototype", () => {
  const observeOwn = 'hook(Object.hasOwn(Kind, "enumMember"));';
  const result = checkReordering({
    source: [installEnumSetter, callBefore, enumInitializer, observeOwn].join("\n"),
    candidate: [enumInitializer, installEnumSetter, callBefore, observeOwn].join("\n"),
    units: [2],
  });
  assert.deepEqual(result.before, { output: "before\nhook\nfalse\n", exports: {} });
  assert.deepEqual(result.after, { output: "before\ntrue\n", exports: {} });
  assert.deepEqual(
    result.verdict.refusal.scheduleFailure.movedUnits.map(({ id }) => id),
    [2]
  );
});

const ordinaryEnumPromises = ["first", "second", "third"].map((key) => `object-prototype-own-absent:${key}`);

function refuteEnumCrossing(entry, log, promises) {
  const keys = promises.map((promise) => promise.slice("object-prototype-own-absent:".length));
  execFileSync(process.env.HOST_STOP_EVIDENCE, ["enum", entry, log, ...keys]);
}

test("a single enum write changes the exported binding at an unanswered hook", () => {
  const { entry, operation } = stageMove(
    'hook("before"); var Kind = (r => (r.item = "a", r))(Kind || {}); export { Kind };',
    [1],
    movedLeaf
  );
  refuteEnumCrossing(entry, operation, ["object-prototype-own-absent:item"]);
});

// The crossing control has an ambient hook. The strict alternative binds
// the same calls locally and makes their arguments observable after import.
function localEvents(entry, dir, operation, flags) {
  const local = path.join(dir, path.basename(entry));
  writeFileSync(
    local,
    ["export const events = [];", "function hook(...args) { events.push(args); }", readFileSync(entry, "utf8")].join(
      "\n"
    )
  );
  // Even when the reference can run the call, crossing it still requires
  // all outcomes. Account for the two new declarations before the fixture.
  const [request] = JSON.parse(readFileSync(operation, "utf8"));
  const crossing = path.join(dir, "crossing.json");
  const units = request.units.map((id) => id + 2);
  writeFileSync(crossing, JSON.stringify([{ ...request, units }]));
  const refused = strictRefusal([...flags, local, crossing, path.join(dir, "crossed")]);
  assert.equal(refused.reference.end, "normal");
  assert.equal(refused.guarantee, "up-to-stop");
  assert.ok(refused.allOutcomesFailure);
  return local;
}

function checkHookPreview(entry, dir, expected) {
  const preload = path.join(dir, "observe.mjs");
  writeFileSync(preload, printHook);
  for (const file of [entry, path.join(dir, "preview", path.basename(entry))]) {
    assert.deepEqual(observeModule(file, preload), expected);
  }
}

function checkEnumCrossing(name, promises, observation, Kind) {
  const fixture = path.join(import.meta.dirname, "../../fixtures", name);
  const entry = path.join(fixture, "entry.mjs");
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "ordinary-enum-"));
  const args = (out, keys) => [
    ...keys.flatMap((key) => ["--host-promise", key]),
    entry,
    path.join(fixture, "operations.json"),
    path.join(dir, out),
  ];
  // The per-key promises do not answer the hook lookup.
  const keys = [...promises, "ecmascript"];
  const operation = path.join(fixture, "operations.json");
  refuteEnumCrossing(entry, operation, promises);
  const [request] = JSON.parse(readFileSync(operation, "utf8"));
  const [initializer] = request.units;
  const preview = previewAfterRefusal(["--report-exchanges", ...args("preview", keys)], {
    level: "up-to-stop",
    stop: "hook",
  });
  assert.ok(
    preview.allOutcomesFailure.exchangeInventory.refusals.some(
      ([before, after]) => before === initializer - 1 && after === initializer
    )
  );
  assert.deepEqual(
    preview.hostPromises.filter((p) => p.impliedBy === null).map((p) => p.id),
    keys
  );
  checkHookPreview(entry, dir, { output: `before\n${observation.join(" ")}\n`, exports: { Kind } });
  const local = localEvents(
    entry,
    dir,
    operation,
    keys.flatMap((key) => ["--host-promise", key])
  );
  const expected = { output: "", exports: { events: [["before"], observation], Kind } };
  assert.deepEqual(observeModule(local), expected);
  const ordered = path.join(dir, "ordered");
  const log = path.join(dir, "ordered.json");
  const units = Array.from({ length: initializer + 3 }, (_, i) => i);
  writeFileSync(log, JSON.stringify([{ ...request, units }]));
  certify(local, log, ordered, ["--host-promise", "ecmascript"]);
  assert.deepEqual(observeModule(path.join(ordered, "entry.mjs")), expected);
  for (const key of promises) {
    const refused = strictRefusal(
      args(
        key.slice(key.indexOf(":") + 1),
        promises.filter((p) => p !== key)
      )
    );
    const { obligationCode, pivotUnit, missingHostPromises } = refused.refusal.scheduleFailure;
    assert.equal(obligationCode, "structural_initializer_may_throw_ahead");
    assert.equal(pivotUnit, initializer);
    assert.deepEqual(missingHostPromises, [key]);
  }
}

test("ordinary enum: refute crossing the hook under first-write promises and certify a local ordered prefix", () => {
  checkEnumCrossing("ordinary_enum", ordinaryEnumPromises, ["first,second,third", true, "allowed"], {
    first: "one",
    second: "two",
    third: "three",
  });
});

test("numeric enum: refute crossing the hook with every converted key promised and certify a local ordered prefix", () => {
  checkEnumCrossing(
    "numeric_enum",
    ["low", "0", "description", "high", "4.5"].map((k) => `object-prototype-own-absent:${k}`),
    ["0,low,description,high,4.5", true],
    { 0: "low", low: 0, description: "example", high: 4.5, 4.5: "high" }
  );
});

const numericInit = 'var Kind = (r => (r[(r.high = 4.5)] = "high", r))(Kind || {});';
const forwardPromise = "object-prototype-own-absent:high";
const reversePromise = "object-prototype-own-absent:4.5";

test("a reverse setter observes the completed forward write", () => {
  const result = checkReordering({
    source: [callBefore, numericInit].join("\n"),
    candidate: [numericInit, callBefore].join("\n"),
    setup: 'Object.defineProperty(Object.prototype, "4.5", { set(name) { console.log(name, this[name]); } });',
    units: [1],
    promises: [forwardPromise],
  });
  assert.deepEqual(result.before, { output: "before\nhigh 4.5\n", exports: {} });
  assert.deepEqual(result.after, { output: "high 4.5\nbefore\n", exports: {} });
  assert.deepEqual(result.verdict.refusal.scheduleFailure.missingHostPromises, [reversePromise]);
});

test("a read-only forward key throws before the reverse write", () => {
  const result = checkReordering({
    source: [callBefore, numericInit].join("\n"),
    candidate: [numericInit, callBefore].join("\n"),
    setup: 'Object.defineProperty(Object.prototype, "high", { value: 1 });',
    units: [1],
    promises: [reversePromise],
  });
  assert.deepEqual(result.before, { output: "before\n", error: "TypeError" });
  assert.deepEqual(result.after, { output: "", error: "TypeError" });
  assert.deepEqual(result.verdict.refusal.scheduleFailure.missingHostPromises, [forwardPromise]);
});

test("a numeric enum requires a fresh receiver even with both prototype promises", () => {
  const existing = 'Kind = { set "4.5"(name) { hook(name, this[name]); } };';
  const result = checkReordering({
    source: [existing, callBefore, numericInit].join("\n"),
    candidate: [existing, numericInit, callBefore].join("\n"),
    units: [0, 2],
    promises: [forwardPromise, reversePromise],
  });
  assert.deepEqual(result.before, { output: "before\nhigh 4.5\n", exports: {} });
  assert.deepEqual(result.after, { output: "high 4.5\nbefore\n", exports: {} });
});

for (const [name, assignments, keys] of [
  ["repeated numeric value", 'r[(r.low = 4)] = "low", r[(r.high = 4.0)] = "high"', ["low", "high", "4"]],
  ["static key colliding with a reverse key", 'r["4"] = "old", r[(r.high = 4)] = "high"', ["4", "high"]],
  ["different reverse label", 'r[(r.high = 4)] = "other"', ["high", "4"]],
]) {
  test(`refuse an ordinary enum with ${name}`, () => {
    const init = `var Kind = (r => (${assignments}, r))(Kind || {});`;
    checkReordering({
      source: [callBefore, init].join("\n"),
      candidate: [init, callBefore].join("\n"),
      units: [1],
      promises: keys.map((k) => `object-prototype-own-absent:${k}`),
    });
  });
}

test("promises on the prototype do not protect the enum cell from an earlier write", () => {
  const existing = "Kind = { set first(value) { hook(value); } };";
  const init = 'var Kind = (e => (e.first = "own", e.second = "two", e.third = "three", e))(Kind || {});';
  const result = checkReordering({
    source: [existing, callBefore, init].join("\n"),
    candidate: [existing, init, callBefore].join("\n"),
    units: [0, 2],
    promises: ordinaryEnumPromises,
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
    units: [1, 2],
    promises: ["native-array-iteration"],
  });
  assert.deepEqual(result.before, { output: "", error: "ReferenceError" });
  assert.deepEqual(result.after, { output: "x\n", exports: {} });
});

test("a saved array iterator reads live values and stays exhausted", () => {
  const { entry, operation, out } = stageMove(
    `const items = ["a", "b"];
    const values = Array.prototype[Symbol.iterator];
    const cursor = values.call(items);
    const first = cursor.next().value;
    items[1] = "changed";
    const second = cursor.next().value;
    const done = cursor.next().done;
    items[2] = "later";
    const stillDone = cursor.next().done;
    if (first !== "a" || second !== "changed" || !done || !stillDone) throw 1;
    export { first, second, done, stillDone };`,
    [0],
    movedLeaf
  );
  const verdict = certify(entry, operation, out, [...windowFlags(out), "--host-promise", "ecmascript"]);
  assert.equal(verdict.reference.world, "deployment");
  assert.equal(verdict.certificateStartup.world, "deployment");
  const expected = { output: "", exports: { first: "a", second: "changed", done: true, stillDone: true } };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
});

test("a materialized array iterator cannot silently skip a getter", () => {
  const { entry, operation, out } = stageMove(
    `const items = ["a"];
    const cursor = Array.prototype[Symbol.iterator].call(items);
    Object.defineProperty(items, "0", { get() { throw new RangeError(); } });
    cursor.next();`,
    [0],
    movedLeaf
  );
  const refused = strictRefusal([...windowFlags(out), "--host-promise", "ecmascript", entry, operation, out]);
  assert.equal(refused.reference.reason, "Array iterator needs an own data element");
  assert.deepEqual(observeModule(entry), { output: "", error: "RangeError" });
});

test("extract a dense extension table spread with the iterator patch still ahead of it", () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "array_spread");
  const entry = path.join(fixture, "entry.mjs");
  const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "extension-table-"));
  function split(name) {
    const log = path.join(dir, name + ".json");
    const out = path.join(dir, name);
    writeFileSync(log, JSON.stringify(operations));
    return { out, log, args: ["--host-promise", "ecmascript", entry, log, out] };
  }

  const accepted = split("ordered");
  const missing = strictRefusal([entry, accepted.log, accepted.out]);
  assert.equal(missing.guarantee, "all-outcomes");
  assert.equal(missing.reference.reason, "unsupported host reference Array");
  const verdict = certify(entry, accepted.log, accepted.out, ["--host-promise", "ecmascript"]);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "extensions.mjs", "formats.mjs", "iterator.mjs"]);
  const before = observeModule(entry);
  assert.deepEqual(before, {
    output: "",
    exports: { iterations: 1, formats: ["png", "jpeg", "avif"] },
  });
  assert.deepEqual(observeModule(path.join(accepted.out, "entry.mjs")), before);

  operations[0].imports = { "entry.mjs": ["formats.mjs", "iterator.mjs", "extensions.mjs"] };
  operations[0].moves[2].importOrder = ["extensions.mjs"];
  refuseStagedSchedule(split("advanced").args);
});

test("an inert function declaration preserves facts for a later own member read", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "inert-prefix-own-member-"));
  const entry = path.join(dir, "entry.mjs");
  const operations = path.join(dir, "operations.json");
  const out = path.join(dir, "split");
  writeFileSync(
    entry,
    [
      'const settings = { audio: { extension: "audio.webm" } };',
      "function identity(value) { return value; }",
      '["retained"];',
      'const formats = ["mp3", settings.audio.extension];',
      "export { formats, identity };",
    ].join("\n")
  );
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "formats.mjs",
        units: [0, 3],
        importOrder: [],
        imports: { "entry.mjs": ["formats.mjs"] },
      },
    ])
  );
  certifyMove(entry, operations, out);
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
    units: [0, 2],
    promises: [],
  });
  assert.deepEqual(result.before, { output: "", exports: { formats: ["after"] } });
  assert.deepEqual(result.after, { output: "", exports: { formats: ["before"] } });
});

const nativeIteration = ["--host-promise", "native-array-iteration"];

test("advance two dense string-array spread initializers under native array iteration", () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "array_spread");
  const entry = path.join(fixture, "advance.mjs");
  const operations = path.join(fixture, "advance.json");
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "advance-array-spread-"));
  const out = path.join(dir, "split");
  // A replaced iterator may throw or call back, so startup needs the promise.
  strictRefusal(["--host-promise", "ecmascript", entry, operations, out]);
  certifyEquivalence(["--host-promise", "ecmascript", entry, operations, path.join(dir, "weak")], 0, "up-to-stop");
  certify(entry, operations, out, nativeIteration);
  const expected = {
    output: "",
    exports: {
      formats: ["mp4", "webm", "png", "jpeg"],
      prefixes: ["date:", "name:", "path:"],
      marker: ":",
      version: 7,
    },
  };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, path.basename(entry))), expected);
});

test("dense spread: refute crossing the hook and certify an ordered producer and consumer split", () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "array_spread");
  const entry = path.join(fixture, "reacquired.mjs");
  const operations = path.join(fixture, "reacquired.json");
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reacquire-array-"));
  refuseStagedSchedule(["--host-promise", "ecmascript", entry, operations, path.join(dir, "no-native")]);
  execFileSync(process.env.HOST_STOP_EVIDENCE, ["spread", entry, operations]);
  const preview = path.join(dir, "preview");
  const verdict = previewAfterRefusal([...nativeIteration, entry, operations, preview], {
    stop: "hook",
    level: "up-to-stop",
  });
  assert.deepEqual(
    verdict.hostPromises.map((p) => p.id),
    ["native-array-iteration"]
  );
  const prefixes = ["date:", "name:", "path:", "type:"];
  checkHookPreview(entry, dir, { output: "initialize\n", exports: { prefixes } });
  const local = localEvents(entry, dir, operations, nativeIteration);
  const expected = { output: "", exports: { events: [["initialize"]], prefixes } };
  assert.deepEqual(observeModule(local), expected);

  // Keep the effect with the producer. The consumer imports terms.
  const ordered = path.join(dir, "ordered");
  const recipe = path.join(dir, "ordered.json");
  const source = path.basename(entry);
  writeFileSync(
    recipe,
    JSON.stringify([
      { source, target: "terms.mjs", units: [0, 1, 2, 3], importOrder: [], imports: { [source]: ["terms.mjs"] } },
      {
        source,
        target: "prefixes.mjs",
        units: [4],
        importOrder: ["terms.mjs"],
        imports: { [source]: ["terms.mjs", "prefixes.mjs"] },
      },
    ])
  );
  certify(local, recipe, ordered);
  assert.deepEqual(observeModule(path.join(ordered, source)), expected);
});

test("advance an empty spread above the depth needed to allocate the copy", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "empty-spread-"));
  const entry = path.join(dir, "entry.mjs");
  const operations = path.join(dir, "moves.json");
  const out = path.join(dir, "out");
  writeFileSync(entry, 'const empty = []; ["retained"]; const copy = [...empty]; export { copy };');
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "early.mjs",
        units: [0, 2],
        importOrder: [],
        imports: { "entry.mjs": ["early.mjs"] },
      },
    ])
  );
  strictRefusal([entry, operations, out]);
  certifyEquivalence([entry, operations, path.join(dir, "weak")], 0, "up-to-stop");
  certify(entry, operations, out, nativeIteration);
  const expected = { output: "", exports: { copy: [] } };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
});

test("advance two native spreads that finish before their flattened literal", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "unequal-spread-depths-"));
  const entry = path.join(dir, "entry.mjs");
  const operations = path.join(dir, "moves.json");
  const out = path.join(dir, "out");
  const first = Array.from({ length: 5 }, (_, i) => `a${i}`);
  const second = Array.from({ length: 10 }, (_, i) => `b${i}`);
  const declarations = [`const first = ${JSON.stringify(first)};`, `const second = ${JSON.stringify(second)};`];
  const spread = "const combined = [...first, ...second];";
  const visible = "export { combined };";
  writeFileSync(entry, [...declarations, '["retained"];', spread, visible].join("\n"));
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "combined.mjs",
        units: [0, 1, 3],
        importOrder: [],
        imports: { "entry.mjs": ["combined.mjs"] },
      },
    ])
  );
  certify(entry, operations, out, nativeIteration);
  const expected = { output: "", exports: { combined: [...first, ...second] } };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
  const mutate = 'first[Symbol.iterator] = function* () { yield "changed"; };';
  const refused = checkReordering({
    source: [...declarations, mutate, spread, visible].join("\n"),
    candidate: [...declarations, spread, mutate, visible].join("\n"),
    units: [0, 1, 3],
    promises: ["native-array-iteration"],
  });
  assert.deepEqual(refused.before, { output: "", exports: { combined: ["changed", ...second] } });
  assert.deepEqual(refused.after, expected);
});

for (const [name, mutation, spreadUnit] of [
  [
    "Array.prototype iterator",
    `const original = Array.prototype[Symbol.iterator];
    Array.prototype[Symbol.iterator] = function () {
      return this === extensions ? original.call(["other"]) : original.call(this);
    };`,
    3,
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
    4,
  ],
  ["aliased index assignment", 'const alias = extensions; alias[0] = "other";', 3],
  ["intervening index assignment", 'extensions[0] = "other";', 2],
  ["indirect array mutation", `function mutate(xs) { xs[0] = "other"; } mutate(extensions);`, 3],
  ["intervening index accessor", `Object.defineProperty(extensions, "0", { get() { return "other"; } });`, 2],
]) {
  test(`refuse advancing a dense spread across an ${name} change`, () => {
    const array = 'const extensions = ["example-format"];';
    const spread = "const formats = [...extensions];";
    const visible = "export { formats };";
    const source = [array, mutation, spread, visible].join("\n");
    const candidate = [array, spread, mutation, visible].join("\n");
    const result = checkReordering({ source, candidate, units: [0, spreadUnit], promises: ["native-array-iteration"] });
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
    units: [0, 1, 3],
  });
  assert.deepEqual(before.exports, { snapshot: 0, threshold: 6 });
  assert.deepEqual(after.exports, { snapshot: 1, threshold: 6 });
});
