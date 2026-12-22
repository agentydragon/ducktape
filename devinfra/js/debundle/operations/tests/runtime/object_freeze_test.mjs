import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const native = ["--host-promise", "native-object-freeze"];
const prologue = 'console.log("before");';
const initializer = 'const options = Object.freeze({ enabled: true, mode: "basic" });';

function split(source, units, flags, status) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "object-freeze-"));
  const entry = path.join(dir, "entry.mjs");
  const ops = path.join(dir, "operations.json");
  const out = path.join(dir, "out");
  writeFileSync(entry, source);
  writeFileSync(
    ops,
    JSON.stringify([
      { source: "entry.mjs", target: "options.mjs", units, importOrder: [], imports: { "entry.mjs": ["options.mjs"] } },
    ])
  );
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", ...flags, entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stderr + run.stdout);
  const verdict = JSON.parse(run.stdout);
  if (status === 1) {
    assert.equal(verdict.status, "rejected");
    assert.ok(verdict.refusal.scheduleFailure, run.stdout);
    assert.equal(existsSync(out), false);
  }
  return { dir, entry, out, verdict };
}

test("move a call of the native freeze method on a fresh record", () => {
  const observe = [
    'const field = Object.getOwnPropertyDescriptor(options, "enabled");',
    "console.log(field.value, field.enumerable, field.writable, field.configurable, Object.isExtensible(options));",
    "try { options.enabled = false; } catch (error) { console.log(error.name); }",
    "try { options.extra = true; } catch (error) { console.log(error.name); }",
    "export { options };",
  ].join("\n");
  const { entry, out, verdict } = split([prologue, initializer, observe].join("\n"), [1], native, 0);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "options.mjs"]);
  assert.deepEqual(
    verdict.hostPromises.map(({ id }) => id),
    ["native-object-freeze"]
  );
  const before = observeModule(entry);
  assert.deepEqual(before, {
    output: "before\ntrue true false false false\nTypeError\nTypeError\n",
    exports: { options: { enabled: true, mode: "basic" } },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
});

for (const flags of [[], ["--host-promise", "ecmascript"]]) {
  test(`a replaced freeze method can report the reordered call (${flags.at(-1) || "no promise"})`, () => {
    const { dir, entry } = split([prologue, initializer].join("\n"), [1], flags, 1);
    const host = path.join(dir, "host.mjs");
    const reordered = path.join(dir, "reordered.mjs");
    writeFileSync(
      host,
      'const freeze = Object.freeze; Object.freeze = o => { if (o?.mode === "basic") console.log("freeze"); return freeze(o); };'
    );
    writeFileSync(reordered, [initializer, prologue].join("\n"));
    assert.equal(observeModule(entry, host).output, "before\nfreeze\n");
    assert.equal(observeModule(reordered, host).output, "freeze\nbefore\n");
  });
}

test("the ambient promise does not cover a local Object receiver", () => {
  const shadow = 'const Object = { freeze(value) { console.log("local freeze"); return value; } };';
  const { dir, entry } = split([shadow, prologue, initializer].join("\n"), [0, 2], native, 1);
  const reordered = path.join(dir, "reordered.mjs");
  writeFileSync(reordered, [shadow, initializer, prologue].join("\n"));
  assert.equal(observeModule(entry).output, "before\nlocal freeze\n");
  assert.equal(observeModule(reordered).output, "local freeze\nbefore\n");
});

test("freezing an existing receiver would change an earlier writable field", () => {
  const record = "const options = { enabled: true };";
  const assign = "options.enabled = false; console.log(options.enabled);";
  const freeze = "const same = Object.freeze(options);";
  const { dir, entry } = split(
    [record, assign, freeze, "console.log(same === options);"].join("\n"),
    [0, 3],
    native,
    1
  );
  const reordered = path.join(dir, "reordered.mjs");
  writeFileSync(reordered, [record, freeze, assign].join("\n"));
  assert.deepEqual(observeModule(entry), { output: "false\ntrue\n", exports: {} });
  assert.deepEqual(observeModule(reordered), { output: "", error: "TypeError" });
});

test("a property initializer with an observable call still runs in source order", () => {
  const effect = 'const options = Object.freeze({ enabled: (console.log("field"), true) });';
  const { dir, entry } = split([prologue, effect].join("\n"), [1], native, 1);
  const reordered = path.join(dir, "reordered.mjs");
  writeFileSync(reordered, [effect, prologue].join("\n"));
  assert.equal(observeModule(entry).output, "before\nfield\n");
  assert.equal(observeModule(reordered).output, "field\nbefore\n");
});
