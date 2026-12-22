import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const tmp = process.env.TEST_TMPDIR;
function write(name, source) {
  const file = path.join(tmp, name);
  writeFileSync(file, source);
  return file;
}

const setup = "const cache = {}; cache.options = 1;";
const build = 'const icon = (0, runtime.group)((0, runtime.child)({ type: "path" }));';
const entry = write("entry.mjs", [setup, build, "export { icon };"].join("\n"));
const early = write("early.mjs", [build, setup, "export { icon };"].join("\n"));

function split(name, units, status) {
  const move = write(
    name + ".json",
    JSON.stringify([
      { source: "entry.mjs", target: "icons.mjs", units, importOrder: [], imports: { "entry.mjs": ["icons.mjs"] } },
    ])
  );
  const out = path.join(tmp, name);
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, move, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, status, result.stdout + result.stderr);
  assert.equal(existsSync(out), status === 0);
  return JSON.parse(result.stdout);
}

const ordered = split("ordered", [0, 1, 2], 0);
assert.deepEqual(ordered.modules.toSorted(), ["entry.mjs", "icons.mjs"]);
const emitted = path.join(tmp, "ordered", "entry.mjs");
const failure = split("advanced", [2], 1).refusal.scheduleFailure;
assert.equal(failure.obligationCode, "structural_initializer_may_throw_ahead");
assert.equal(failure.pivotUnit, 2);

// The callee's forwarded getter runs before evaluation of its child argument.
const runtime = write(
  "runtime.mjs",
  `
  globalThis.factory = { group: child => ({ child }) };
  globalThis.runtime = {
    get group() { return factory.group; },
    child(props) { return props.key ?? props.type; },
  };
`
);
const namespace = write(
  "namespace.mjs",
  `
  Object.defineProperty(factory, "group", { get() {
    if (this !== factory) throw new Error("wrong receiver");
    console.log("group");
    throw new SyntaxError("forwarded getter");
  } });
`
);
const child = write(
  "child.mjs",
  `
  Object.defineProperty(Object.prototype, "key", { get() {
    console.log(this.type);
    throw new RangeError("child key");
  } });
`
);
const blocked = write("blocked.mjs", 'Object.defineProperty(Object.prototype, "options", { value: 0 });');

for (const file of [entry, emitted, early]) {
  assert.deepEqual(observeModule(file, runtime), { output: "", exports: { icon: { child: "path" } } });
}
for (const [hooks, first] of [
  [[namespace, child], { output: "group\n", error: "SyntaxError" }],
  [[child], { output: "path\n", error: "RangeError" }],
]) {
  for (const file of [entry, emitted]) {
    assert.deepEqual(observeModule(file, runtime, ...hooks), first);
    assert.deepEqual(observeModule(file, runtime, blocked, ...hooks), { output: "", error: "TypeError" });
  }
  assert.deepEqual(observeModule(early, runtime, blocked, ...hooks), first);
}
