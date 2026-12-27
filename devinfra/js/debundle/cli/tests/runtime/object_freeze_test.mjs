import assert from "node:assert/strict";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

const prologue = 'console.log("before");';
const initializer = 'const options = Object.freeze({ enabled: true, mode: "basic" });';

function split(source, selectors, host, status) {
  const spec = stageSpec(source, selectors, { owner: "options", host });
  const { entry, out } = spec;
  const dir = path.dirname(entry);
  const run = runDebundle(specArgs(spec, ["--placement-only"]));
  assert.equal(run.status, status, run.stderr + run.stdout);
  const verdict = JSON.parse(run.stdout);
  if (status === 1) {
    assert.equal(verdict.status, "rejected");
    assert.ok(verdict.refusal.scheduleFailure, run.stdout);
    assert.equal(existsSync(out), false);
  }
  return { dir, entry, out, verdict };
}

test("a replaced freeze method can report the reordered call", () => {
  const { dir, entry } = split([prologue, initializer].join("\n"), [binding("options")], undefined, 1);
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

test("the ambient promise does not cover a local Object receiver", () => {
  const shadow = 'const Object = { freeze(value) { console.log("local freeze"); return value; } };';
  const { dir, entry } = split(
    [shadow, prologue, initializer].join("\n"),
    [binding("Object"), binding("options")],
    { builtins: ["ecmascript"] },
    1
  );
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
    [binding("options"), binding("same")],
    { builtins: ["ecmascript"] },
    1
  );
  const reordered = path.join(dir, "reordered.mjs");
  writeFileSync(reordered, [record, freeze, assign].join("\n"));
  assert.deepEqual(observeModule(entry), { output: "false\ntrue\n", exports: {} });
  assert.deepEqual(observeModule(reordered), { output: "", error: "TypeError" });
});

test("a property initializer with an observable call still runs in source order", () => {
  const effect = 'const options = Object.freeze({ enabled: (console.log("field"), true) });';
  const { dir, entry } = split([prologue, effect].join("\n"), [binding("options")], { builtins: ["ecmascript"] }, 1);
  const reordered = path.join(dir, "reordered.mjs");
  writeFileSync(reordered, [effect, prologue].join("\n"));
  assert.equal(observeModule(entry).output, "before\nfield\n");
  assert.equal(observeModule(reordered).output, "field\nbefore\n");
});
