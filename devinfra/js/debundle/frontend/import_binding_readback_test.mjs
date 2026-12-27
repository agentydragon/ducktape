import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

// Split the provider so Debundle must check the retained entry before publishing.
function stage(name, body) {
  const root = path.join(process.env.TEST_TMPDIR, name);
  mkdirSync(root);
  const entry = path.join(root, "entry.mjs");
  const config = path.join(root, "config.yaml");
  const modules = path.join(root, "modules");
  mkdirSync(path.join(modules, "provider"), { recursive: true });
  writeFileSync(path.join(root, "helper.mjs"), "export let count = 1; export const record = { count: 0 };");
  writeFileSync(entry, 'import { count as seed, record } from "./helper.mjs";\n' + body);
  writeFileSync(
    config,
    `main_chunk_id: main
inputs: { root: ., js_list_path: js-files.txt }
chunks:
  main:
    file: entry.mjs
    unassigned_mode: { kind: inline_in_entry }
    imports: [{ chunk: provider }]
  provider:
    file: helper.mjs
    module_roots: [provider]
    import_order: [count]
    unassigned_mode: { kind: inline_in_entry }
    imports: [{ module: count }]
`
  );
  writeFileSync(
    path.join(modules, "provider/count.yaml"),
    `members:
  - selector: { binding: { name: count } }
imports: []
`
  );
  function split(accepted, flags = []) {
    const out = path.join(root, flags.length ? "preview" : "out");
    const result = spawnSync(
      process.env.DEBUNDLE,
      [...flags, "--spec-config", config, "--modules-root", modules, entry, out],
      { encoding: "utf8" }
    );
    assert.ifError(result.error);
    assert.equal(result.status, accepted ? 0 : 1, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.status, accepted ? "accepted" : "rejected");
    assert.equal(existsSync(out), accepted);
    if (!accepted) assert.equal(verdict.certificateStartup, undefined);
    return { verdict, emitted: path.join(out, "entry.mjs") };
  }
  return { entry, split };
}

for (const [name, body, startupFailure] of [
  [
    "update",
    "seed++;",
    "reference startup stopped at schedule position 2: uncaught engine error: assignment to constant variable",
  ],
  ["closure", "export const update = () => { seed += 2; };"],
  ["destructuring", "export const update = () => { ({ seed } = { seed: 2 }); };"],
  ["loop-target", "for (seed of [2]) {}", "reference startup stopped at schedule position 2: opaque code"],
]) {
  const { entry, split } = stage(name, body);
  const { verdict } = split(false);
  // Startup preempts the binding diagnostic only for the two top-level writes.
  const assignment = "entry.mjs: assignment to imported binding seed";
  if (startupFailure) {
    assert.equal(verdict.reason, startupFailure);
    assert.equal(split(false, ["--placement-only"]).verdict.reason, assignment);
    await assert.rejects(import(pathToFileURL(entry)), TypeError);
  } else {
    assert.equal(verdict.reason, assignment);
    const { update } = await import(pathToFileURL(entry));
    assert.throws(update, TypeError);
  }
}

const valid = stage(
  "shadow-and-property",
  "const update = (seed) => ++seed; record.count++; export const value = seed + update(2) + record.count;"
);
const { verdict, emitted } = valid.split(true);
assert.equal(verdict.mode, "certified_startup");
assert.equal(verdict.guarantee, "all_outcomes");
assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
assert.equal(verdict.reference.end, "normal");
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "helper.mjs", "provider/count.mjs"]);
const original = await import(pathToFileURL(valid.entry));
assert.equal(original.value, 5);
assert.equal((await import(pathToFileURL(emitted))).value, original.value);

// Both bindings start with the same value. Retargeting the export changes
// which live cell a consumer observes after advance().
const source =
  "let current = 3; const spare = 3; export { current as value }; export function advance() { current++; }";
for (const [name, emitted, nextValue] of [
  ["correct-cell", "\n" + source, 4],
  ["wrong-cell", source.replace("current as value", "spare as value"), 3],
]) {
  const file = path.join(process.env.TEST_TMPDIR, name + ".mjs");
  writeFileSync(file, emitted);
  const namespace = await import(pathToFileURL(file));
  assert.deepEqual(Object.keys(namespace), ["advance", "value"]);
  assert.equal(namespace.value, 3);
  namespace.advance();
  assert.equal(namespace.value, nextValue);

  const result = spawnSync(process.env.BINDING_READBACK, [source, file], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, name === "correct-cell" ? 0 : 1, result.stderr);
  if (name === "wrong-cell") assert.match(result.stderr, /module syntax differs at statement 2/);
}
