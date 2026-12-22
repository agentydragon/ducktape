import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { runSpec } from "../../cli_fixture.mjs";

for (const [file, after] of [
  ["entry.mjs", 0],
  ["live.mjs", 1],
]) {
  test(`a call distinguishes a default expression from a live export in ${file}`, async () => {
    const { entry, importOutput } = runSpec("exports_defaults", { entry: file, flags: ["--renames=off"] });
    for (const api of [await import(entry), await importOutput()]) {
      assert.equal(api.default, 0);
      assert.equal(api.advance(), 1);
      assert.equal(api.current, 1);
      assert.equal(api.default, after);
    }
  });
}

test("moving just the counter would make advance write to a read-only import", () => {
  const { verdict } = runSpec("exports_defaults", { config: "state_only.yaml", flags: ["--renames=off"], expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/);
});

test("refuse a split that initializes the counter before the default snapshot", async () => {
  const { entry, verdict } = runSpec("exports_defaults", { entry: "early.mjs", flags: ["--renames=off"], expected: 1 });
  const api = await import(entry);
  assert.equal(api.default, undefined);
  assert.equal(api.current, 0);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("an exported writer's mutation survives its throw in the fixed split", async () => {
  const source = path.join(import.meta.dirname, "../../fixtures/cli/exports_live_throw/entry.mjs");
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "live-throw-"));
  const out = path.join(root, "out");
  execFileSync(process.env.GRAPH_REALIZATION, ["live-throw", source, out, path.join(root, "work")]);

  // The production CLI and the staged proof fixture select the same two files.
  const request = path.join(root, "batch.json");
  const cli = path.join(root, "cli");
  const batch = {
    op: "batch",
    moves: [{ source: "entry.mjs", target: "counter.mjs", units: [0, 1, 2], importOrder: [] }],
    imports: { "entry.mjs": ["counter.mjs"] },
  };
  writeFileSync(request, JSON.stringify([batch]));
  certifyStartup([source, request, cli]);
  for (const dir of [out, cli]) assert.deepEqual(readdirSync(dir).sort(), ["counter.mjs", "entry.mjs"]);
  for (const file of ["counter.mjs", "entry.mjs"]) {
    assert.deepEqual(readFileSync(path.join(cli, file)), readFileSync(path.join(out, file)));
  }

  // The entry still needs the counter. Declaring no requests must refuse before publication.
  writeFileSync(request, JSON.stringify([{ ...batch, imports: { "entry.mjs": [] } }]));
  strictRefusal([source, request, path.join(root, "refused")]);

  async function observe(file) {
    const api = await import(pathToFileURL(file).href);
    const { read, write, writeThenThrow } = api;
    const state = () => {
      assert.strictEqual(api.read, read);
      return [read(), api.count, api.alias, api.snapshot];
    };
    const trace = [state()];
    assert.equal(write(2), 2);
    trace.push(state());
    for (const value of [5, 9]) {
      assert.throws(
        () => writeThenThrow(value),
        (error) => error === 7
      );
      trace.push(state());
    }
    return trace;
  }

  const original = await observe(source);
  assert.deepEqual(original, [
    [0, 0, 0, 0],
    [2, 2, 2, 0],
    [5, 5, 5, 0],
    [9, 9, 9, 0],
  ]);
  assert.deepEqual(await observe(path.join(out, "entry.mjs")), original);
});
