import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const copiesLeaf = { target: "copies.mjs", importOrder: [], imports: { "entry.mjs": ["copies.mjs"] } };

async function split(source, units, layout, expected) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "lexical-"));
  const entry = path.join(root, "entry.mjs");
  const deployment = path.join(root, "deployment.json");
  const moves = path.join(root, "moves.json");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  writeFileSync(deployment, JSON.stringify({ version: 1, profile: "standalone-ecmascript" }));
  writeFileSync(
    moves,
    JSON.stringify([
      {
        source: "entry.mjs",
        units,
        ...layout,
      },
    ])
  );
  const run = spawnSync(process.env.OPERATIONS, ["--deployment", deployment, entry, moves, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expected ? 0 : 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(out), expected);
  if (!expected) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    assert(
      verdict.refusal.scheduleFailure?.crossedUnits.some((u) => u.id === 1),
      run.stdout
    );
    return;
  }
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(out, "copies.mjs"), "utf8"), /right/);
  const original = await import(pathToFileURL(entry));
  const emitted = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.deepEqual({ ...emitted }, { ...original });
}

await split(
  "const seed = 42; const left = seed; const right = seed; export { left, right };",
  [0, 2],
  copiesLeaf,
  true
);
// The source remains in place for each individual alias; two exchanges
// need the earlier copy as a live input at their new prefixes.
await split(
  "const seed = 7; let copy = seed; const left = copy; const marker = true; const right = copy; export { left, right, marker };",
  [0, 1, 4],
  copiesLeaf,
  true
);
await split(
  "const seed = 42; const left = seed; const right = left; export { left, right };",
  [0, 2],
  { target: "copies.mjs", importOrder: ["entry.mjs"], imports: { "entry.mjs": ["copies.mjs"] } },
  false
);

// A proved numeric conversion can move across an independent copy, but
// reading the crossed declaration itself would hit its temporal dead zone.
await split(
  "const seed = 42; const left = seed; const right = +seed; export { left, right };",
  [0, 2],
  copiesLeaf,
  true
);
await split(
  "const seed = 42; const left = seed; const right = +left; export { left, right };",
  [0, 2],
  { target: "copies.mjs", importOrder: ["entry.mjs"], imports: { "entry.mjs": ["copies.mjs"] } },
  false
);
