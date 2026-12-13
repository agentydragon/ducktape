import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

export async function replay(output, name, source, expectedHash, observe, outputEntry = "entry.mjs") {
  // A bundle change requires reviewing the ordinal-to-upstream-file mapping.
  assert.equal(createHash("sha256").update(source).digest("hex"), expectedHash, name);
  const dir = path.join(output, name);
  mkdirSync(dir);
  const entry = path.join(dir, "entry.mjs");
  writeFileSync(entry, source);
  const original = observe(await import(pathToFileURL(entry)));
  const operations = fileURLToPath(new URL(name + ".json", import.meta.url));
  const out = path.join(dir, "split");
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  if (verdict.status === "rejected") {
    assert.equal(run.status, 1, run.stderr);
    assert.equal(existsSync(out), false);
    return { verdict, out };
  }
  assert.equal(verdict.status, "accepted");
  assert.equal(run.status, 0, run.stderr);
  assert.deepEqual(observe(await import(pathToFileURL(path.join(out, outputEntry)))), original);
  return { verdict, out, entry };
}
