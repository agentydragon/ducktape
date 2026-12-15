import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

async function nodeEntry(file) {
  return { api: await import(pathToFileURL(file)) };
}

export async function replay(
  output,
  name,
  source,
  expectedHash,
  observe,
  {
    flags,
    load = nodeEntry,
    spec,
    outputEntry = "entry.mjs",
    operations = fileURLToPath(new URL(name + ".json", import.meta.url)),
  }
) {
  // Revisit the spec and the ownership measurement when the input changes.
  assert.equal(createHash("sha256").update(source).digest("hex"), expectedHash, name);
  const dir = path.join(output, name);
  mkdirSync(dir);
  const entry = path.join(dir, "entry.mjs");
  writeFileSync(entry, source);
  const input = await load(entry);
  const original = observe(input.api);
  const out = path.join(dir, "split");
  const request = spec
    ? [
        "--renames=on",
        "--spec-config",
        path.join(spec, "config.yaml"),
        "--modules-root",
        path.join(spec, "modules"),
        "--chunk",
        "main=entry.mjs",
        entry,
      ]
    : [entry, operations];
  const run = spawnSync(process.env.OPERATIONS, [...flags, ...request, out], { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  if (verdict.status === "rejected") {
    assert.equal(run.status, 1, run.stderr);
    assert.equal(existsSync(out), false);
    return { verdict, out };
  }
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  for (const move of verdict.guarantees) {
    assert.equal(move.level, "all-outcomes");
    assert.equal(move.coverage, "covered");
  }
  assert.equal(run.status, 0, run.stderr);
  assert.ok(verdict.modules.length > 1, "expected a split");
  console.log(name, verdict.modules.length, "modules");
  const graph = await load(path.join(out, outputEntry));
  assert.deepEqual(observe(graph.api), original);
  return { verdict, out, graph };
}
