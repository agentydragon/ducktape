import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";
import { runSpec } from "../../cli_fixture.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

const ecmascriptHost = { builtins: ["ecmascript"] };

function run(entry, members, host, inputFiles, options = {}) {
  const staged = stageExistingSelectorSpec(entry, [{ id: "bindings", members, imports: options.moduleImports }], {
    host,
    inputFiles,
    ...options,
  });
  return { out: staged.out, result: runDebundle(staged.args) };
}

function split(source, members, host, flags = []) {
  const staged = stageSelectorSpec(source, [{ id: "worker", members }], { host, flags });
  return { entry: staged.entry, out: staged.out, result: runDebundle(staged.args) };
}

// Getters and iterators log each step, so the output pins evaluation order.
const iterable =
  "const log = []; const items = { [Symbol.iterator]() { let i = 0; return { next() { log.push(`next ${i}`); return { value: i, done: i++ > 3 }; }, return() { log.push('return'); return {}; } }; } };";
const getters =
  "const log = []; const source = { get a() { log.push('a'); return 1; }, get b() { log.push('b'); return 2; } };";

// Each case observes through the exported `seen` instead of the console, so
// certified startup runs to the end of the module. Iterator protocols read the
// global `Symbol`, which needs the ECMAScript host promise.
for (const [name, source, members, host] of [
  [
    "an object pattern with a rename and a default",
    "const a = 2; const { x, y: renamed, z = a + 1 } = { x: a, y: [a] }; export const seen = [x, renamed, z]; export { x, renamed, z };",
    ["a", "x", "renamed", "z"],
  ],
  [
    "an array pattern with a hole and a rest element over an observable iterator",
    `${iterable} let [p, , q, ...rest] = items; export const seen = [p, q, rest, log]; export { p, q, rest };`,
    ["log", "items", "p", "q", "rest"],
    ecmascriptHost,
  ],
  [
    "an array pattern that closes its iterator early",
    `${iterable} const [p, , q] = items; export const seen = [p, q, log]; export { p, q };`,
    ["log", "items", "p", "q"],
    ecmascriptHost,
  ],
  [
    "getters read in pattern order with an effect after them",
    `${getters} const { b, a } = source; log.push('after'); export const seen = [log, a, b]; export { a, b };`,
    ["log", "source", "a", "b"],
  ],
  [
    "an object rest that reads the remaining getters after the selected ones",
    `${getters} const { b, ...others } = source; log.push('after'); export const seen = [log, b, others]; export { b, others };`,
    ["log", "source", "b", "others"],
  ],
  [
    "a default that writes to its source",
    "const o = { x: 1 }; const { x, z = (o.x = 5) } = o; export const seen = [x, z, o.x]; export { x, z };",
    ["o", "x", "z"],
  ],
  [
    "array assignments that swap, skip a hole and write the array they read",
    "const seen = (() => { let a = 1, b = 2, c = 3; [a, b] = [b, a]; [, c] = [5]; const live = [1, 2]; [live[1], live[2]] = live; return [a, b, c, live]; })(); const x = 1; export { seen, x };",
    ["seen", "x"],
    ecmascriptHost,
  ],
  [
    "one declarator list mixing patterns and a name",
    "const o = { x: 1, y: [2, 3] }; const { x } = o, [p, r] = o.y, s = x + 1; export const seen = [x, p, r, s]; export { x, p, s };",
    ["o", "x", "p", "r", "s"],
  ],
]) {
  test(`move ${name}`, () => {
    const { entry, out, result } = split(source, members, host);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/worker.mjs"]);
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

test("object assignment patterns preserve getter order, RHS identity, and pre-super branches", () => {
  const source = `export const seen = (() => {
    const log = [];
    const getPair = (tag) => ({
      tag,
      get a() { log.push(tag + ":a"); return 1; },
      get b() { log.push(tag + ":b"); return 2; },
    });
    class Base {}
    class Derived extends Base {
      constructor(first, second) {
        let x = 0, y = 0, assignmentResult;
        if (first) {
          let input = getPair("if");
          assignmentResult = ({ a: x, b: y } = input);
          if (assignmentResult !== input) throw "assignment result changed";
        } else assignmentResult = second && ({ a: x, b: y } = getPair("and"));
        super();
        this.result = [x, y, assignmentResult && assignmentResult.tag];
      }
    }
    return [new Derived(true, false).result, new Derived(false, true).result,
      new Derived(false, false).result, log];
  })();`;
  const { entry, out, result } = split(source, ["seen"]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  assert.deepEqual(observeModule(entry).exports.seen, [
    [1, 2, "if"],
    [1, 2, "and"],
    [0, 0, false],
    ["if:a", "if:b", "and:a", "and:b"],
  ]);
});

test("a subclass constructor assigns an array pattern to members", () => {
  const source = `class Cell { constructor() { this.value = 0; } }
  class Base {}
  class Renderer extends Base {
    constructor(ready) {
      super();
      this.first = new Cell();
      this.second = new Cell();
      this.started = false;
      ready && ([this.first.value, this.second.value] = this.start(), this.started = true);
    }
    start() { return ["one", "two"]; }
  }
  export const seen = [new Renderer(true), new Renderer(false)].map((r) => [r.first.value, r.second.value, r.started]);
  export { Renderer };`;
  const { entry, out, result } = split(source, ["Cell", "Base", "Renderer"], undefined, ["--equivalence-only"]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  assert.deepEqual(observeModule(entry).exports.seen, [
    ["one", "two", true],
    [0, 0, false],
  ]);
});

test("object assignment pattern abrupt completion preserves earlier writes", () => {
  const source = `export const seen = (() => {
    const holder = { x: 0 };
    let y = 0;
    const log = [];
    const input = {
      get a() { log.push("a"); return 7; },
      get b() { log.push("b"); throw "blocked"; },
    };
    let caught;
    try { ({ a: holder[(log.push("target"), "x")], b: y } = input); } catch (error) { caught = error; }
    return [holder.x, y, log, caught];
  })();`;
  const { entry, out, result } = split(source, ["seen"]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  assert.deepEqual(observeModule(entry).exports.seen, [7, 0, ["target", "a", "b"], "blocked"]);
});

for (const [name, source, members, reason] of [
  [
    "getter reads moved ahead of an effect",
    `${getters} log.push('before'); const { b, a } = source; console.log(log); export { a, b };`,
    ["log", "source", "b", "a"],
    /statement 2 of entry\.mjs and statement 3 of entry\.mjs/,
  ],
  [
    "an object rest copy moved ahead of an effect",
    `${getters} log.push('before'); const { b, ...others } = source; console.log(log); export { others, b };`,
    ["log", "source", "b", "others"],
    /statement 2 of entry\.mjs and statement 3 of entry\.mjs/,
  ],
  [
    "a destructured name moved away from its writer",
    "let [a, b] = [1, 2]; a = 5; console.log(a, b); export { a };",
    ["a", "b"],
    /assignment to imported binding a/,
  ],
]) {
  test(`refuse ${name}`, () => {
    const { out, result } = split(source, members);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, reason);
    assert.equal(existsSync(out), false);
  });
}

test("a consumer imports several names a moved pattern binds", () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "destructuring");
  const { entry, out, verdict } = runSpec("destructuring", {
    entry: "consumer.mjs",
    chunks: ["provider=provider.mjs"],
  });
  assert.deepEqual(verdict.modules.toSorted(), ["consumer.mjs", "provider.mjs", "provider/bindings.mjs"]);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "", exports: { seen: [1, 2, 3, 11, "pair,first,provider done"] } });
  assert.deepEqual(readFileSync(path.join(out, "consumer.mjs")), readFileSync(entry));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});
