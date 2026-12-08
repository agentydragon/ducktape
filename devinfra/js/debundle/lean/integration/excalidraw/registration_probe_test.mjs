import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "error-registration-"));
const entry = path.join(dir, "main.mjs");
const base = "https://fixture.invalid/assets/";
const slot = "buildIds";

function run(source) {
  writeFileSync(entry, source);
  return spawnSync(process.env.EDITOR_INIT_RUNNER, ["--probe-registration", base, slot, entry], { encoding: "utf8" });
}
function native(source) {
  const ctx = vm.createContext({});
  vm.runInContext("globalThis.window = globalThis; Error.stackTraceLimit = 1", ctx);
  new vm.Script(source, { filename: base + "main.mjs" }).runInContext(ctx);
  return ctx[slot];
}
const body = (before, after) => `!(function () {
  const host = typeof window !== "undefined" ? window : {};
  ${before}
  const error = new host.Error();
  ${after}
  const key = error.stack;
  host.buildIds = host.buildIds || {};
  host.buildIds[key] = "example";
})();`;
for (const padding of ["", "\n\n// 🚲\n"]) {
  const source = padding + body("", "");
  const [[stack, debugId]] = Object.entries(native(source));
  const result = run(source);
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.deepEqual(report.registration, { stack, debugId });
  assert.equal(report.completedSourceUnits, 1);
  assert.equal(report.ending, "normal");
}
// The page's feature guard selects the registry; a symbol key and its spelling
// address separate properties. Exercise both the global and the read binding.
const symbols =
  body("", "") +
  `
(function () {
  const factory = Symbol;
  const key = typeof Symbol === "function" && typeof Symbol.for === "function" ? Symbol.for("label") : null;
  if (typeof factory !== "function" || typeof key !== "symbol") throw 1;
  const again = factory.for("la" + "bel");
  if (key !== again || key === factory.for("other")) throw 2;
  const table = { label: 1 };
  table[key] = 2;
  if (table[again] !== 2 || table.label !== 1) throw 3;
})();
`;
native(symbols);
const registry = run(symbols);
assert.equal(registry.status, 0, registry.stderr);
assert.equal(JSON.parse(registry.stdout).ending, "normal", registry.stdout);
// Template objects are allocated before real source units, even when their
// tagged literal appears later. They must not supply the capture location.
const tagged = body("", "") + "\nfunction tag(parts) { return parts[0]; }\nconst label = tag`later`;";
const withSetup = run(tagged);
assert.equal(withSetup.status, 0, withSetup.stderr);
const setupReport = JSON.parse(withSetup.stdout);
assert.equal(setupReport.syntheticSetupUnits, 1);
assert.equal(setupReport.completedSourceUnits, 3);
assert.deepEqual(Object.entries(native(tagged)), [[setupReport.registration.stack, setupReport.registration.debugId]]);
// A normal JS return alone is insufficient: a replaced stack no longer
// registers the physical constructor frame. Actual setter and data override.
for (const after of ['error.stack = "custom";', 'delete error.stack; error.stack = "custom";']) {
  const source = body("", after);
  assert.deepEqual(Object.keys(native(source)), ["custom"]);
  const result = run(source);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /registry key differs/);
}
const replaced = body("", "")
  .replace("new host.Error()", "new obj.Error()")
  .replace("const error", "const obj = {Error: null}; const error");
assert.throws(() => native(replaced), /not a constructor/);
assert.notEqual(run(replaced).status, 0);
const ambiguous = run(body("", "new host.Error();"));
assert.notEqual(ambiguous.status, 0);
assert.match(ambiguous.stderr, /expected one constructor site/);
// A constructor in another function has a different frame, even when it
// ultimately returns an intrinsic Error and the identifier is named Error.
const indirect =
  body("", "").replace("new host.Error()", "new Error()") + "\nfunction Error() { return new window.Error(); }";
const otherFrame = run(indirect);
assert.notEqual(otherFrame.status, 0);
assert.match(otherFrame.stderr, /expected a supported anonymous IIFE/);
// Verify module hoisting and every lookup-table write in V8 and CoreJS.
// UTF-16 indexing must keep the two halves of an astral character distinct.
const alphabet = "b🚲a";
const source =
  body("", "") +
  `
if (i !== undefined || end !== undefined) throw 1;
const letters = ${JSON.stringify(alphabet)}, forward = [], reverse = [];
for (var i = 0, end = letters.length; i < end; ++i)
  (forward[i] = letters[i], reverse[letters.charCodeAt(i)] = i);
if (i !== end || end !== ${alphabet.length}) throw 2;
${Array.from(
  { length: alphabet.length },
  (_, i) =>
    `if (forward[${i}] !== ${JSON.stringify(alphabet[i])} || reverse[${alphabet.charCodeAt(i)}] !== ${i}) throw 3;`
).join("\n")}
`;
native(source);
const loop = run(source);
assert.equal(loop.status, 0, loop.stderr);
assert.equal(JSON.parse(loop.stdout).ending, "normal", loop.stdout);
