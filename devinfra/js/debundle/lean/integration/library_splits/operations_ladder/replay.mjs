import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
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
    outputEntry = "entry.mjs",
    operations = fileURLToPath(new URL(name + ".json", import.meta.url)),
  }
) {
  // A bundle change requires reviewing the ordinal-to-upstream-file mapping.
  assert.equal(createHash("sha256").update(source).digest("hex"), expectedHash, name);
  const dir = path.join(output, name);
  mkdirSync(dir);
  const entry = path.join(dir, "entry.mjs");
  writeFileSync(entry, source);
  const input = await load(entry);
  const original = observe(input.api);
  const out = path.join(dir, "split");
  const run = spawnSync(process.env.OPERATIONS, [...flags, entry, operations, out], { encoding: "utf8" });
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
  const graph = await load(path.join(out, outputEntry));
  assert.deepEqual(observe(graph.api), original);
  function rejectImports(imports) {
    const moves = JSON.parse(readFileSync(operations));
    const last = moves.at(-1);
    last.imports = { ...last.imports, ...imports };
    const request = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, name + "-early.json");
    writeFileSync(request, JSON.stringify(moves));
    const target = path.join(dir, "early");
    const result = spawnSync(process.env.OPERATIONS, [...flags, entry, request, target], { encoding: "utf8" });
    assert.ifError(result.error);
    const rejected = JSON.parse(result.stdout);
    assert.equal(result.status, 1, result.stderr);
    assert.equal(rejected.status, "rejected");
    assert.equal(rejected.certificateStartup, undefined);
    assert.equal(existsSync(target), false);

    assert.equal(rejected.refusal.operation, moves.length, rejected.reason);
    return rejected.refusal;
  }
  return { verdict, out, entry, input, graph, rejectImports };
}
