import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/callback_registration");
const tmp = process.env.TEST_TMPDIR;
const inOrder = ["host.mjs", "counter.mjs", "register.mjs", "advance.mjs"];
const earlyWrite = ["host.mjs", "counter.mjs", "advance.mjs", "register.mjs"];

function split(name, order, expectedExit) {
  const moves = [
    { source: "entry.mjs", target: "register.mjs", units: [2], importOrder: ["host.mjs", "counter.mjs"] },
    { source: "entry.mjs", target: "advance.mjs", units: [3], importOrder: ["counter.mjs"] },
  ];
  const log = path.join(tmp, `${name}.json`);
  writeFileSync(log, JSON.stringify([{ op: "batch", moves, imports: { "entry.mjs": order } }]));
  const out = path.join(tmp, name);
  const result = spawnSync(process.env.OPERATIONS, ["--lower-all", path.join(fixture, "entry.mjs"), log, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  assert.equal(existsSync(out), expectedExit === 0);
  return { out, verdict: JSON.parse(result.stdout) };
}

async function observe(tree, mode) {
  // Give each run fresh module cells, including after a failed import.
  const dir = mkdtempSync(path.join(tmp, `${mode}-`));
  cpSync(tree, dir, { recursive: true, dereference: true });
  const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
  host.mode = mode;
  const startup = import(pathToFileURL(path.join(dir, "entry.mjs")));
  if (mode === "throw") await assert.rejects(startup, { name: "Error", message: "registration failed" });
  else await startup;
  const { read } = await import(pathToFileURL(path.join(dir, "counter.mjs")));
  assert.equal(host.retained, read);
  return { immediate: host.immediate, after: host.retained() };
}

// The proof compares modeled programs. The reference startup takes only the
// "later" path through this JavaScript host. The other schedules are Node probes.
// Browser coverage assumes the host model calls back into the actual closure
// with its live cells, and ends at the first model stop (../SPEC.md).
test("one successful startup misses a write moved ahead of callback registration", async () => {
  const { out, verdict } = split("split", inOrder, 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  const refused = split("refused", earlyWrite, 1);
  const { movedUnits, crossedUnits } = refused.verdict.refusal.scheduleFailure;
  assert.deepEqual(
    movedUnits.map((unit) => unit.candidate.module),
    ["advance.mjs"]
  );
  assert.deepEqual(
    crossedUnits.map((unit) => unit.candidate.module),
    ["register.mjs"]
  );

  // Run the refused order using the actual emitted workers. Only the entry's bare imports change.
  const mutant = path.join(tmp, "mutant");
  cpSync(out, mutant, { recursive: true });
  writeFileSync(path.join(mutant, "entry.mjs"), earlyWrite.map((file) => `import "./${file}";\n`).join(""));

  for (const [mode, expected, reordered] of [
    ["later", { immediate: undefined, after: 1 }, { immediate: undefined, after: 1 }],
    ["now", { immediate: 0, after: 1 }, { immediate: 1, after: 1 }],
    // Both startups succeed and the synchronous callback returns 7 in both.
    // Only the retained call reveals which write happened last.
    ["write", { immediate: 7, after: 8 }, { immediate: 7, after: 7 }],
    ["throw", { immediate: undefined, after: 0 }, { immediate: undefined, after: 1 }],
  ]) {
    assert.deepEqual(await observe(fixture, mode), expected, `original: ${mode}`);
    assert.deepEqual(await observe(out, mode), expected, `split: ${mode}`);
    assert.deepEqual(await observe(mutant, mode), reordered, `early write: ${mode}`);
  }
});
