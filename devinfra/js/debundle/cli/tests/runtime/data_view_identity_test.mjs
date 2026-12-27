import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { certifyStartup } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

async function split(body) {
  const spec = stageSpec("const convert = Object;\n" + body, [binding("convert")], {
    host: { builtins: ["ecmascript"] },
  });
  certifyStartup(specArgs(spec));
  return [await import(spec.entry), await import(path.join(spec.out, "entry.mjs"))];
}

test("ordinary property identity survives replacement while evaluating later arguments", async () => {
  const modules = await split(`
    const DataView = 7;
    function original() { throw 1; }
    function replacement() { throw 2; }
    const root = { DataView: original };
    let log = "";
    function change() { log += "c"; root.DataView = replacement; }
    function finish() { log += "f"; }
    const saved = convert(root.DataView, change(), finish());
    if (saved !== original || root.DataView !== replacement || DataView !== 7 || log !== "cf") throw 3;
    function stop() { log += "s"; throw 4; }
    try { convert(root.DataView, stop(), finish()); } catch (error) { if (error !== 4) throw error; }
    if (log !== "cfs") throw 5;
    export const result = [saved === original, root.DataView === replacement, DataView, log];
  `);
  for (const api of modules) assert.deepEqual(api.result, [true, true, 7, "cfs"]);
});

// A test-local snapshot of actual references. Do not invoke an accessor to
// establish a data property, or infer anything about an identifier binding.
function matches(root, expected) {
  const field = Object.getOwnPropertyDescriptor(root, "DataView");
  return Boolean(
    expected &&
    field &&
    Object.hasOwn(field, "value") &&
    field.value === expected.value &&
    field.writable === expected.writable &&
    field.enumerable === expected.enumerable &&
    field.configurable === expected.configurable &&
    Object.getPrototypeOf(field.value) === expected.prototype
  );
}

test("the global data property is independent of a same-named lexical binding", async () => {
  const modules = await split(`
    export function read(root, DataView, change, finish) {
      const saved = convert(root.DataView, change(), finish());
      return [saved, root.DataView, DataView];
    }
    export function tag(value) { return Object.prototype.toString.call(value); }
  `);
  for (const api of modules) {
    const context = createContext({});
    const root = runInContext("globalThis", context);
    const descriptor = Object.getOwnPropertyDescriptor(root, "DataView");
    const expected = { ...descriptor, prototype: runInContext("Function.prototype", context) };
    const original = expected.value;
    assert.equal(runInContext("DataView", context), original);
    runInContext("let DataView = 7;", context);
    const shadow = runInContext("DataView", context);
    assert.equal(shadow, 7);
    assert.ok(matches(root, expected));
    assert.ok(!matches(root, undefined));
    assert.ok(!matches(root, { ...expected, value: DataView }));
    assert.ok(!matches(root, { ...expected, enumerable: !descriptor.enumerable }));

    const replacement = runInContext("(function DataView() {})", context);
    const effects = [];
    Object.defineProperty(expected.prototype, Symbol.toStringTag, {
      configurable: true,
      get() {
        assert.equal(this, original);
        effects.push("tag");
        return "custom";
      },
    });
    assert.ok(Symbol.toStringTag in original);
    assert.ok(matches(root, expected));
    const result = api.read(
      root,
      shadow,
      () => {
        effects.push("change");
        root.DataView = replacement;
        assert.ok(!matches(root, expected));
      },
      () => effects.push("finish")
    );
    assert.deepEqual(result, [original, replacement, 7]);
    assert.deepEqual(effects, ["change", "finish"]);
    assert.equal(api.tag(result[0]), "[object custom]");
    assert.deepEqual(effects, ["change", "finish", "tag"]);
    delete expected.prototype[Symbol.toStringTag];
    assert.equal(api.tag(result[0]), "[object Function]");
    Object.defineProperty(root, "DataView", descriptor);
    assert.ok(matches(root, expected));
    Object.setPrototypeOf(original, null);
    assert.ok(!matches(root, expected));
    delete root.DataView;
    assert.ok(!matches(root, expected));
  }
});

test("an inherited getter is not own data and receives the original receiver", async () => {
  const modules = await split(`
    export function read(root, next) {
      return convert(root.DataView, next());
    }
  `);
  const expected = { ...Object.getOwnPropertyDescriptor(globalThis, "DataView"), prototype: Function.prototype };
  for (const api of modules) {
    const events = [];
    const root = Object.create({
      get DataView() {
        assert.equal(this, root);
        events.push("get");
        return DataView;
      },
    });
    assert.ok(!matches(root, expected));
    assert.deepEqual(events, []);
    assert.equal(
      api.read(root, () => events.push("next")),
      DataView
    );
    assert.deepEqual(events, ["get", "next"]);
    Object.defineProperty(root, "DataView", {
      get() {
        throw new Error("abrupt");
      },
    });
    assert.ok(!matches(root, expected));
    assert.throws(() => api.read(root, () => events.push("late")), /abrupt/);
    assert.deepEqual(events, ["get", "next"]);
  }
});
