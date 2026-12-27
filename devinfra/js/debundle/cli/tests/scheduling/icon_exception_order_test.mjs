import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const tmp = process.env.TEST_TMPDIR;
function write(name, source) {
  const file = path.join(tmp, name);
  writeFileSync(file, source);
  return file;
}

const setup = "const cache = {}; cache.options = 1;";
const build = 'const icon = (0, runtime.group)((0, runtime.child)({ type: "path" }));';
const source = [setup, build, "export { icon };"].join("\n");
const early = write("early.mjs", [build, setup, "export { icon };"].join("\n"));

const { entry, out, verdict } = runSelectorSpec({
  source,
  mode: "placement_only",
  owners: [
    {
      name: "icons",
      bindings: ["cache", "icon"],
      sourceMatches: [{ match: "cache.options = 1;", claimStatement: true }],
    },
  ],
});
assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/icons.mjs"]);
const emitted = path.join(out, "entry.mjs");
const advanced = runSelectorSpec({
  source,
  mode: "placement_only",
  owners: [{ name: "icons", bindings: ["icon"] }],
  expectedExit: 1,
});
assert.equal(advanced.verdict.refusal.scheduleFailure.candidate.unit, 2);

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
