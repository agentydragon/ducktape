import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../TestSupport/observe_module.mjs";

const tmp = process.env.TEST_TMPDIR;
function write(name, source) {
  const file = path.join(tmp, name);
  writeFileSync(file, source);
  return file;
}

// Operations lowers the capture, conditional writer and exported wrapper.
// The dependency and intervening declarations keep their own world actions.
write("dependency.mjs", "export const initialize = () => ({});");
function writeProvider({ callee = "define", assigned = "value" } = {}) {
  write(
    "helper.mjs",
    `
    import { initialize } from "./dependency.mjs";
    const define = Object.defineProperty;
    const writeField = (target, key, value) => key in target
      ? ${callee}(target, key, { value, writable: true, enumerable: true, configurable: true })
      : target[key] = ${assigned};
    const shim = initialize();
    const factory = () => ({});
    const forward = (target, key, desc) => define(target, key, desc);
    const publicField = (target, key, value) => (writeField(target, key, value), value);
    export { publicField as field };
  `
  );
}
writeProvider();

// The Lean runner, Operations and Node all load the same entry.
const entry = path.join(tmp, "entry.mjs");
function program(...statements) {
  writeFileSync(entry, ['import { field } from "./helper.mjs";', ...statements].join("\n"));
  return entry;
}

function checkField(mode) {
  const run = spawnSync(process.env.FIELD_HELPER_TEST, [tmp, "helper.mjs", mode], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 0, `${mode}: ${run.stdout}${run.stderr}`);
}

function split(name, units, status) {
  const request = write(
    name + ".json",
    JSON.stringify([{ source: "entry.mjs", target: "cache.mjs", units, importOrder: ["helper.mjs"] }])
  );
  const out = path.join(tmp, name);
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--host-promise", "ecmascript", entry, request, out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, status, `${name}: ${run.stdout}${run.stderr}`);
  assert.equal(existsSync(out), status === 0);
  if (status === 0) assert.ok(existsSync(path.join(out, "cache.mjs")));
  return { verdict: JSON.parse(run.stdout), emitted: path.join(out, "entry.mjs") };
}

const ctor = "var Bounds = class Local { static cache() { return Local.boundsCache; } };";
const before = 'console.log("own before", Object.hasOwn(Bounds, "boundsCache"));';
const set = 'field(Bounds, "boundsCache", new WeakMap());';
const alias = "var Alias = Bounds;";
const inspect = `const desc = Object.getOwnPropertyDescriptor(Alias, "boundsCache");
console.log("own after", desc.value instanceof WeakMap && Alias.cache() === desc.value, desc.writable, desc.enumerable, desc.configurable);`;
const after = "own after true true true true\n";

// An inherited key selects the captured defineProperty. Its ordinary
// descriptor can itself inherit a getter that throws during conversion.
const inherited = 'Object.defineProperty(Function.prototype, "boundsCache", { configurable: true, value: 0 });';
const present = write("inherited.mjs", inherited);
const getter = write(
  "getter.mjs",
  `
  ${inherited}
  Object.defineProperty(Object.prototype, "get", {
    __proto__: null, configurable: true,
    get() {
      if (Object.hasOwn(this, "value") && this.value instanceof WeakMap) {
        delete Object.prototype.get;
        throw new RangeError("descriptor getter");
      }
    }
  });
`
);

program(ctor, before, set, alias, inspect);
const ordered = split("ordered", [1, 2, 3, 4], 0);
for (const file of [entry, ordered.emitted]) {
  const expected = { output: "own before false\n" + after, exports: {} };
  assert.deepEqual(observeModule(file), expected);
  assert.deepEqual(observeModule(file, present), expected);
  assert.deepEqual(observeModule(file, getter), { output: "own before false\n", error: "RangeError" });
}

const advanced = split("advanced", [1, 3, 4], 1).verdict.refusal.scheduleFailure;
assert.equal(advanced.obligationCode, "structural_initializer_may_throw_ahead");
assert.equal(advanced.pivotUnit, 3);
program(ctor, set, before, alias, inspect);
assert.deepEqual(observeModule(entry), { output: "own before true\n" + after, exports: {} });
assert.deepEqual(observeModule(entry, getter), { output: "", error: "RangeError" });

// The same write can cross an unrelated declaration.
program(ctor, 'const marker = "retained";', set, alias, inspect, "console.log(marker);");
const independent = split("independent", [1, 3, 4], 0);
for (const file of [entry, independent.emitted]) {
  assert.deepEqual(observeModule(file), { output: after + "retained\n", exports: {} });
  assert.deepEqual(observeModule(file, getter), { output: "", error: "RangeError" });
}

// Move the class and its alias, leaving the write in the entry.
program(ctor, set, alias, inspect);
checkField("class-alias");
const retained = split("retained-field", [1, 3], 0);
for (const file of [entry, retained.emitted]) {
  assert.deepEqual(observeModule(file), { output: after, exports: {} });
  assert.deepEqual(observeModule(file, getter), { output: "", error: "RangeError" });
}

function reenter(name, callback) {
  return write(
    name + ".mjs",
    `
    ${inherited}
    const define = Object.defineProperty;
    Object.defineProperty = function (target, key, descriptor) {
      if (key === "boundsCache" && descriptor.value instanceof WeakMap) {
        ${callback}
      }
      return define(target, key, descriptor);
    };
  `
  );
}

// Mutating the class through its inner name preserves the outer binding.
// Replacing that binding in the callback or the value argument breaks the alias.
const callback = reenter("update", "target.update();");
for (const mode of ["alias", "alias-callback", "alias-tail"]) {
  const update = mode === "alias-callback" ? "Bounds = class Replacement {}" : "Local.updated = true";
  const header = `var Bounds = class Local { static update() { ${update} } };`;
  const call =
    mode === "alias-tail" ? 'field(Bounds, "boundsCache", (Bounds = class Replacement {}, new WeakMap()));' : set;
  const same = 'console.log("same", Alias === Bounds, "updated", Alias.updated === true);';
  program(header, call, alias, same);
  checkField(mode);
  const original = { output: `same true updated ${mode === "alias"}\n`, exports: {} };
  assert.deepEqual(observeModule(entry, callback), original);
  const candidate = split(mode, [1, 3], mode === "alias" ? 0 : 1);
  if (mode === "alias") {
    assert.deepEqual(observeModule(candidate.emitted, callback), original);
  } else if (mode === "alias-callback") {
    const failure = candidate.verdict.refusal.scheduleFailure;
    assert.equal(failure.obligationCode, "structural_moved_region_access");
    assert.equal(failure.regionWitness.subject.binding.name, "Bounds");
    assert.equal(failure.regionWitness.accessingUnit, 2);
  } else {
    assert.match(candidate.verdict.reason, /assignment to imported binding Bounds/);
  }
  program(header, alias, call, same);
  assert.deepEqual(observeModule(entry, callback), {
    output: `same ${mode === "alias"} updated ${mode !== "alias-callback"}\n`,
    exports: {},
  });
}

// The field writer can call read before either captured helper is ready.
// A plain argument leaves the lookup call first; a getter in the argument
// runs even when lookup is not callable.
const reader = (argument) => `var Cache = class {
  static read(record, key) {
    let result;
    const [item] = lookup(${argument}, key);
    result = unwrap(item);
    return result;
  }
};`;
const install = 'field(Cache, "boundsCache", new WeakMap());';
const lookup = "var lookup = (record, key) => [record[key]];";
const unwrap = "var unwrap = item => item.value;";
const readItem = reenter("read-item", 'target.read({ get item() { throw new RangeError("item"); } }, "item");');
const method = reader("record");
const uninitialized = { output: "", error: "TypeError" };
const accessed = { output: "", error: "RangeError" };
program(method, install, lookup, unwrap);
checkField("lookup-guard");
assert.deepEqual(observeModule(entry, readItem), uninitialized);
const early = split("early-lookup", [1, 3, 4], 1).verdict.refusal.scheduleFailure;
assert.equal(early.obligationCode, "structural_moved_region_access");
assert.equal(early.regionWitness.cause.access.capture.binding.name, "lookup");
assert.equal(early.regionWitness.accessingUnit, 1);
assert.deepEqual(observeModule(program(reader("record.item"), install, lookup, unwrap), readItem), accessed);
checkField("lookup-getter");
assert.deepEqual(observeModule(program(method, unwrap, install, lookup), readItem), uninitialized);
assert.deepEqual(observeModule(program(method, lookup, unwrap, install), readItem), accessed);

// Once lookup returns, only an initialized unwrap reaches the second getter.
const readValue = reenter(
  "read-value",
  'target.read({ item: { get value() { throw new RangeError("value"); } } }, "item");'
);
assert.deepEqual(observeModule(program(method, lookup, install, unwrap), readValue), uninitialized);
assert.deepEqual(observeModule(program(method, lookup, unwrap, install), readValue), accessed);

// Check selective lowering and actual execution of the helper body in CoreJS.
function evaluateHelper(mode, init = "{}") {
  program(
    `var receiver = ${init};`,
    'if (field(receiver, "boundsCache", 42) !== 42 || receiver.boundsCache !== 42) throw "wrong field or result";'
  );
  checkField(mode);
}
evaluateHelper("absent");
evaluateHelper("present", "{__proto__: {boundsCache: 0}}");
evaluateHelper("shim");
writeProvider({ assigned: "0" });
evaluateHelper("different-value");
writeProvider({ callee: "value" });
evaluateHelper("near-miss");
