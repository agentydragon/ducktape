import assert from "node:assert/strict";
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { debundle } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/staged_registration");

function split(declaration, expectedExit) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "split-"));
  cpSync(fixture, dir, { recursive: true, dereference: true });
  const source = "entry.mjs";
  const entry = path.join(dir, source);
  writeFileSync(entry, readFileSync(entry, "utf8").replace("var flag = undefined;", declaration));
  const moves = [
    { source, target: "writer.mjs", units: [1, 2], importOrder: [] },
    { source, target: "callback.mjs", units: [3, 4, 6], importOrder: ["host.mjs", "writer.mjs", source] },
  ];
  const imports = { [source]: ["host.mjs", "writer.mjs", "callback.mjs"] };
  const log = path.join(dir, "operations.json");
  writeFileSync(log, JSON.stringify([{ op: "batch", moves, imports }]));
  const out = path.join(dir, "out");
  const verdict = debundle(["--lower-all", entry, log, out], expectedExit);
  return { entry, out, verdict };
}

test("the callback writes through the writer before registration returns or throws", async () => {
  const { out, verdict } = split("var flag = undefined;", 0);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /var flag = undefined/);
  assert.match(readFileSync(path.join(out, "callback.mjs"), "utf8"), /saved\(reader\)/);
  // Strict startup uses the default host. The throw is a separate Node probe.
  for (const fail of [false, true]) {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "load-"));
    cpSync(out, dir, { recursive: true });
    const load = (file) => import(pathToFileURL(path.join(dir, file)));
    const { host } = await load("host.mjs");
    host.fail = fail;
    const start = load("entry.mjs");
    if (fail) await assert.rejects(start, { message: "failed" });
    else {
      const entry = await start;
      assert.equal(entry.result, true);
      assert.equal(entry.seen, true);
      assert.equal(entry.live, true);
    }
    const writer = await load("writer.mjs");
    assert.equal(writer.live, true);
    assert.equal(host.retained(false), false);
    assert.equal(writer.live, false);
    if (!fail) assert.equal((await start).live, false);
  }
});

test("strict startup refuses the crossing for a store changing the initial value", async () => {
  const { entry, verdict } = split("var flag = true;", 1);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);

  // Reproduce the crossing with the original reader. Registration calls it
  // synchronously, while a delayed var initializer still leaves flag undefined.
  const original = await import(pathToFileURL(entry));
  const delayed = path.join(path.dirname(entry), "delayed.mjs");
  const code = readFileSync(entry, "utf8").replace("export var flag = true;", "");
  writeFileSync(delayed, code + "\nexport var flag = true;\n");
  const moved = await import(pathToFileURL(delayed));
  assert.equal(original.result, false);
  assert.equal(moved.result, true);
});
