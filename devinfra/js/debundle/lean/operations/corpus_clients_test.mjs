import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSpec } from "./cli_fixture.mjs";

for (const [file, after] of [
  ["entry.mjs", 0],
  ["live.mjs", 1],
]) {
  test(`a call distinguishes a default expression from a live export in ${file}`, async () => {
    const { entry, importOutput, verdict } = runSpec("clients_defaults", { entry: file, flags: ["--renames=off"] });
    assert.ok(verdict.moves.length > 0);
    for (const api of [await import(entry), await importOutput()]) {
      assert.equal(api.default, 0);
      assert.equal(api.advance(), 1);
      assert.equal(api.current, 1);
      assert.equal(api.default, after);
    }
  });
}

// Known limits outside the plain-library milestone. If the contract grows,
// replace the corresponding difference with equality or a targeted refusal.
test("a command keyed by function name can miss during normal startup", async () => {
  const moved = runSpec("clients_dispatch", { flags: ["--renames=off"] });
  const renamed = runSpec("clients_dispatch", { flags: ["--renames=on"] });
  assert.ok(moved.verdict.moves.length > 0);
  assert.ok(renamed.verdict.moves.length > 0);
  for (const api of [await import(moved.entry), await moved.importOutput()]) {
    assert.equal(api.initialStatus, 200);
    assert.equal(api.dispatch("invoice"), 200);
  }
  const api = await renamed.importOutput();
  assert.equal(api.initialStatus, 404);
  assert.equal(api.dispatch("invoice"), 404);
  assert.equal(api.dispatch("handleInvoice"), 200);
});

test("a fresh entry URL need not give a test runner fresh state after a split", async () => {
  const { entry, out } = runSpec("clients_cache", { flags: ["--renames=off"] });
  async function run(file) {
    const url = pathToFileURL(file).href;
    const a = await import(url + "?test=a");
    const b = await import(url + "?test=b");
    assert.notEqual(a, b);
    return [a.append("first"), b.append("second"), a.append("third")];
  }
  assert.deepEqual(await run(entry), [1, 1, 2]);
  assert.deepEqual(await run(path.join(out, "entry.mjs")), [1, 2, 3]);
});
