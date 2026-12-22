import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

test("the receipt binds the selected bytes and accepts only the normal result 14", async () => {
  const work = mkdtempSync(path.join(process.env.TEST_TMPDIR, "inventory-"));
  const root = path.join(work, "input");
  cpSync(path.join(import.meta.dirname, "../../fixtures/cli/scalar_authored"), root, {
    recursive: true,
    dereference: true,
  });
  const selected = path.join(root, "main.js");
  const decoy = path.join(root, "main.mjs");
  const baseline = readFileSync(selected, "utf8");
  const changed = baseline.replace("a = 2", "a = 5");
  assert.notEqual(changed, baseline);
  const output = (name) => {
    const dest = path.join(work, name);
    mkdirSync(dest);
    return dest;
  };
  const read = async (dir) => (await import(pathToFileURL(path.join(dir, "emitted/main.mjs")))).result;
  const receipt = (dir, reference) => {
    const digest = createHash("sha256").update(readFileSync(selected)).digest("hex");
    return spawnSync(process.env.SCALAR_RECEIPT, [root, dir, reference, digest], { encoding: "utf8" });
  };
  const refuse = (name, reference, diagnostic) => {
    const dir = output(name);
    const run = receipt(dir, reference);
    assert.equal(run.status, 1, run.stderr);
    assert.match(run.stderr, diagnostic);
    assert.equal(existsSync(path.join(dir, "emitted")), false);
  };
  const generic = async (name) => {
    const dir = output(name);
    execFileSync(process.env.SCALAR_AUTHORED, [root, dir], { stdio: "inherit" });
    return read(dir);
  };

  writeFileSync(decoy, changed);
  assert.equal(await generic("generic-before"), 14);
  const before = output("receipt-before");
  const accepted = receipt(before, selected);
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.equal(await read(before), 14);

  // Same executable program and result; even a trailing comment changes the captured bytes.
  writeFileSync(decoy, baseline + "// same result\n");
  refuse("wrong-bytes", decoy, /captured bytes differ from selected source/);

  writeFileSync(decoy, baseline);
  // Same ordinals, names, owners and result, but different helper values.
  // A receipt for the new capture cannot use the old reference bytes.
  const swapped = baseline.replace("a = 2", "a = 3").replace("b = 3", "b = 2");
  writeFileSync(selected, swapped);
  refuse("stale-reference", decoy, /captured bytes differ from selected source/);
  const fresh = output("swapped");
  const renewed = receipt(fresh, selected);
  assert.equal(renewed.status, 0, renewed.stderr);
  assert.equal(await read(fresh), 14);
  const { a } = await import(pathToFileURL(path.join(fresh, "emitted/main/pair.mjs")));
  const { b } = await import(pathToFileURL(path.join(fresh, "emitted/main/middle.mjs")));
  assert.deepEqual([a, b], [3, 2]);

  writeFileSync(selected, changed);
  assert.equal(await generic("generic-after"), 17);
  refuse("wrong-result", selected, /unexpected live result/);
});
