import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/callback_registration");
const tmp = process.env.TEST_TMPDIR;
const inOrder = ["host.mjs", "counter.mjs", "register.mjs", "advance.mjs"];
const earlyWrite = ["host.mjs", "counter.mjs", "advance.mjs", "register.mjs"];

function split(name, order, expectedExit) {
  const moves = [
    { source: "entry.mjs", target: "register.mjs", units: [2], importOrder: ["host.mjs", "counter.mjs"] },
    { source: "entry.mjs", target: "advance.mjs", units: [3], importOrder: ["counter.mjs"] },
  ];
  return transform(name, "entry.mjs", [{ op: "batch", moves, imports: { "entry.mjs": order } }], expectedExit);
}

function transform(name, entry, operations, expectedExit) {
  const log = path.join(tmp, `${name}.json`);
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(tmp, name);
  const result = spawnSync(process.env.OPERATIONS, ["--lower-all", path.join(fixture, entry), log, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  assert.equal(existsSync(out), expectedExit === 0);
  return { out, verdict: JSON.parse(result.stdout) };
}

async function fresh(tree, mode) {
  // Give each run fresh module cells, including after a failed import.
  const dir = mkdtempSync(path.join(tmp, `${mode}-`));
  cpSync(tree, dir, { recursive: true, dereference: true });
  const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
  host.mode = mode;
  return { dir, host };
}

async function observe(tree, mode) {
  const { dir, host } = await fresh(tree, mode);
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
// with its live cells, and ends at the first model stop (../../SPEC.md).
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

test("reentry before let initialization throws through the same retained reader", async () => {
  const move = {
    source: "tdz.mjs",
    target: "reader.mjs",
    units: [1, 2, 3],
    importOrder: ["host.mjs"],
    imports: { "tdz.mjs": ["host.mjs", "reader.mjs"] },
  };
  const { out, verdict } = transform("tdz", "tdz.mjs", [move], 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  const refused = transform("early", "tdz.mjs", [{ ...move, units: [1, 3], importOrder: [] }], 1);
  const { movedUnits, crossedUnits } = refused.verdict.refusal.scheduleFailure;
  assert.deepEqual(
    movedUnits.map((unit) => unit.candidate.module),
    ["reader.mjs"]
  );
  assert.deepEqual(
    crossedUnits.map((unit) => unit.candidate.module),
    ["tdz.mjs"]
  );

  // Advance only the let in the emitted worker. A later delivery alone misses the change.
  const mutant = path.join(tmp, "early-let");
  cpSync(out, mutant, { recursive: true });
  const worker = path.join(mutant, "reader.mjs");
  const code = readFileSync(worker, "utf8");
  const originalOrder = /register\(read\);\s*let value = false;/;
  assert.match(code, originalOrder);
  writeFileSync(worker, code.replace(originalOrder, "let value = false;\nregister(read);"));

  for (const tree of [fixture, out, mutant]) {
    for (const mode of ["later", "catch", "now"]) {
      const { dir, host } = await fresh(tree, mode);
      const startup = import(pathToFileURL(path.join(dir, "tdz.mjs")));
      if (mode === "now" && tree !== mutant) {
        await assert.rejects(startup, ReferenceError);
        assert.throws(() => host.retained(), ReferenceError);
        continue;
      }
      const { read } = await startup;
      assert.equal(host.retained, read);
      assert.equal(host.retained(), false);
      assert.equal(host.immediate, mode === "later" ? undefined : tree === mutant ? false : "ReferenceError");
    }
  }
});

test("two retained slots expose the middle write even when every callback returns the same value", async () => {
  const imports = ["host.mjs", "pair.mjs"];
  const moves = ["save-first.mjs", "save-second.mjs"].map((target, i) => ({
    source: "interleaved.mjs",
    target,
    units: [i + 2],
    importOrder: imports,
  }));
  function build(name, order, status) {
    const batch = { op: "batch", moves, imports: { "interleaved.mjs": [...imports, ...order] } };
    return transform(name, "interleaved.mjs", [batch], status);
  }
  const { out, verdict } = build("interleaved", ["save-first.mjs", "save-second.mjs"], 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  const reversed = ["save-second.mjs", "save-first.mjs"];
  const refused = build("reversed", reversed, 1);
  const { movedUnits, crossedUnits } = refused.verdict.refusal.scheduleFailure;
  assert.deepEqual(
    movedUnits.map((unit) => unit.candidate.module),
    ["save-second.mjs"]
  );
  assert.deepEqual(
    crossedUnits.map((unit) => unit.candidate.module),
    ["save-first.mjs"]
  );

  async function start(tree, order) {
    const { dir, host } = await fresh(tree, "slots");
    const entry = path.join(dir, "interleaved.mjs");
    if (order) writeFileSync(entry, [...imports, ...order].map((file) => `import "./${file}";\n`).join(""));
    await import(pathToFileURL(entry));
    const pair = await import(pathToFileURL(path.join(dir, "pair.mjs")));
    assert.equal(host.saved.length, 2);
    assert.equal(pair.live, false);
    return { pair, saved: host.saved };
  }

  function history(pair, [a, b]) {
    return [a, b, a].map((callback) => [callback(), pair.live]);
  }
  for (const tree of [fixture, out]) {
    const { pair, saved } = await start(tree);
    const [a, b] = saved;
    assert.equal(a, pair.first);
    assert.equal(b, pair.second);
    assert.deepEqual(history(pair, saved), [
      ["written", true],
      ["written", false],
      ["written", true],
    ]);
    assert.throws(
      () => b(true),
      (error) => error === pair.failure
    );
    assert.equal(pair.live, false);
    assert.equal(a(), "written");
    assert.equal(pair.live, true);
  }
  // Save the first callback twice in the emitted code. Startup, all three
  // return values and the final cell agree. Only the middle write differs.
  const alias = path.join(tmp, "alias");
  cpSync(out, alias, { recursive: true });
  const worker = path.join(alias, "save-second.mjs");
  const code = readFileSync(worker, "utf8");
  assert.match(code, /save\(second\)/);
  writeFileSync(worker, code.replace(/\bsecond\b/g, "first"));
  const wrong = await start(alias);
  assert.equal(wrong.saved[0], wrong.saved[1]);
  assert.deepEqual(history(wrong.pair, wrong.saved), [
    ["written", true],
    ["written", true],
    ["written", true],
  ]);

  const mutant = await start(out, reversed);
  assert.deepEqual(history(mutant.pair, mutant.saved), [
    ["written", false],
    ["written", true],
    ["written", false],
  ]);
});
