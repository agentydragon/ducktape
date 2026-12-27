import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

function selectorSplit(source, { bindings = [], sourceMatches = [], importsEntry = false, expectedExit = 0 }) {
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [
      {
        name: "moved",
        bindings,
        sourceMatches,
        imports: importsEntry ? [{ chunk: "main" }] : [],
      },
    ],
    mode: "equivalence_only",
    expectedExit,
  });
  return {
    entry,
    out,
    verdict,
    publish() {
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
      return path.join(out, "entry.mjs");
    },
    refuse() {
      assert.equal(verdict.status, "rejected");
      return verdict;
    },
  };
}

test("swapping prototype additions changes own key order", () => {
  const source = (a, b) => `export function Box() {}
    Box.prototype.${a} = 1;
    Box.prototype.${b} = 1;`;
  const keys = (file) => observeModule(path.join(path.dirname(file), "consumer.mjs")).exports.keys;
  const run = selectorSplit(source("a", "b"), {
    bindings: ["Box"],
    sourceMatches: [{ match: "Box.prototype.b = 1;", claimStatement: true }],
    expectedExit: 1,
  });
  const consumer = path.join(path.dirname(run.entry), "consumer.mjs");
  writeFileSync(
    consumer,
    'import * as api from "./entry.mjs"; export const keys = Reflect.ownKeys(api.Box.prototype);'
  );
  assert.deepEqual(keys(run.entry), ["constructor", "a", "b"]);
  const verdict = run.refuse();
  assert.equal(verdict.refusal?.scheduleFailure?.why, "memory");
  writeFileSync(run.entry, source("b", "a"));
  assert.deepEqual(keys(run.entry), ["constructor", "b", "a"]);
});

test("capturing a var constructor too early throws only when the factory is called", () => {
  const init = "export var Box = function () {};";
  const capture = "export const make = (Ctor => () => new Ctor())(Box);";
  const run = selectorSplit(init + capture, { bindings: ["make"], importsEntry: true, expectedExit: 1 });
  const call = (file) => {
    const consumer = path.join(path.dirname(run.entry), "consumer.mjs");
    writeFileSync(consumer, 'import * as api from "./entry.mjs"; export const ok = api.make() instanceof api.Box;');
    return observeModule(consumer);
  };
  assert.deepEqual(call(run.entry).exports, { ok: true });
  const verdict = run.refuse();
  assert.equal(verdict.refusal?.scheduleFailure?.why, "memory");
  writeFileSync(run.entry, capture + init);
  assert.equal(observeModule(run.entry).error, undefined);
  assert.equal(call(run.entry).error, "TypeError");
});

// Keep the ordered descriptor list: object equality ignores key order, and
// JSON alone drops methods and invokes enumerable getters.
function shape(object) {
  return Reflect.ownKeys(object).map((key) => {
    const d = Object.getOwnPropertyDescriptor(object, key);
    const kind = "value" in d ? [typeof d.value, d.writable] : ["accessor", !!d.get, !!d.set];
    return [key, d.enumerable, d.configurable, ...kind];
  });
}

function observe(entry) {
  const consumer = path.join(path.dirname(entry), "consumer.mjs");
  writeFileSync(
    consumer,
    `import * as api from "./entry.mjs";
     ${shape}
     export const own = shape(api.Box);
     export const proto = shape(api.Box.prototype);
     export const input = api.input;
     export const result = api.result;
     export const repeat = new api.Box().value;
     export const effects = api.effects;`
  );
  return observeModule(consumer);
}

function program(binding, members) {
  return `const input = 4;
    let effects = "";
    class Box {
      ${members}
      get value() {
        effects += "read;";
        const capture = () => input;
        try { throw 7; } catch (input) {
          ${binding}
          return [capture(), read()];
        }
      }
    }
    const result = new Box().value;
    export { Box, result, effects, input };`;
}

const methods = "static z() {} static a() {} z() {} a() {}";
const capture = "const read = () => input;";
for (const [binding, local] of [
  [capture, 7],
  ["const read = (input = 8) => input;", 8],
  ["function read() { var input = 9; return input; }", 9],
]) {
  for (const members of [methods, "static get z() {} static a() {} get z() {} a() {}"]) {
    test(`move a getter across its captured binding: ${binding} ${members}`, () => {
      const source = program(binding, members);
      const run = selectorSplit(source, { bindings: ["effects", "Box"], importsEntry: true });
      const expected = observe(run.entry);
      assert.deepEqual(expected.exports.result, [4, local]);
      assert.equal(expected.exports.effects, "read;read;");
      assert.deepEqual(observe(run.publish()), expected);
    });
  }
}

test("the Node comparison distinguishes key order and accessor descriptors with identical getter results", () => {
  const run = selectorSplit(program(capture, methods), { bindings: ["effects", "Box"], importsEntry: true });
  const original = observe(run.entry).exports;
  for (const members of [
    "static a() {} static z() {} a() {} z() {}",
    "static get z() {} static a() {} get z() {} a() {}",
  ]) {
    writeFileSync(run.entry, program(capture, members));
    const changed = observe(run.entry).exports;
    assert.deepEqual(changed.result, original.result);
    assert.notDeepEqual(changed.own, original.own);
    assert.notDeepEqual(changed.proto, original.proto);
  }
});

for (const first of ["TypeError", "RangeError"]) {
  test(`a moved getter throws ${first} before the second effect`, () => {
    const getter = (error) => `({ get value() { console.log("${error}"); throw new ${error}(); } }).value;`;
    const a = getter(first);
    const b = getter(first === "TypeError" ? "RangeError" : "TypeError");
    const run = selectorSplit(a + b, {
      sourceMatches: [{ match: a, claimStatement: true }],
    });
    const original = observeModule(run.entry);
    assert.deepEqual(original, { output: first + "\n", error: first });
    assert.deepEqual(observeModule(run.publish()), original);

    const swapped = selectorSplit(a + b, {
      sourceMatches: [{ match: b, claimStatement: true }],
      expectedExit: 1,
    });
    const verdict = swapped.refuse();
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
    writeFileSync(swapped.entry, b + a);
    const changed = observeModule(swapped.entry);
    assert.notEqual(changed.output, original.output);
    assert.notEqual(changed.error, original.error);
  });
}
