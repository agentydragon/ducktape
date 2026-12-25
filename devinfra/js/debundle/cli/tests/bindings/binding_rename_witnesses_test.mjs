import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixtures = path.join(import.meta.dirname, "../../fixtures", "binding_rename_witnesses");

// These programs are Node witness inputs, including direct eval and unreachable
// reads used to expose TDZ messages. Materialize the source as modules for Node.
const work = mkdtempSync(path.join(process.env.TEST_TMPDIR, "binding-rename-witnesses-"));

async function load(name) {
  const module = path.join(work, name);
  copyFileSync(path.join(fixtures, name + ".txt"), module);
  return import(pathToFileURL(module));
}

test("direct eval resolves a renamed parameter by its source spelling", async () => {
  const before = await load("eval_before.mjs");
  const after = await load("eval_after.mjs");

  assert.equal(before.read(7), 7);
  assert.throws(() => after.read(7), { name: "ReferenceError" });
});

test("a captured parameter rename can capture, and changes nested callable source", async () => {
  const before = await load("reflection_before.mjs");
  const after = await load("reflection_after.mjs");
  const beforeInner = before.make(5);
  const afterInner = after.make(5);

  assert.equal(beforeInner(2), 7);
  assert.equal(afterInner(2), 4);
  assert.notEqual(before.make.toString(), after.make.toString());
  assert.notEqual(beforeInner.toString(), afterInner.toString());
  assert.equal(before.inferred().name, "beforeName");
  assert.equal(after.inferred().name, "afterName");
  assert.match(before.tdz(), /beforeInitialization/);
  assert.match(after.tdz(), /afterInitialization/);
});
