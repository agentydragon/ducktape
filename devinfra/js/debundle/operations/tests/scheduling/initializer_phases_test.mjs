import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const entry = path.join(import.meta.dirname, "../../fixtures/initializer_phases/entry.mjs");
const prepare = { source: "entry.mjs", target: "prepare.mjs", units: [1], importOrder: ["runtime.mjs"] };
const context = {
  source: "entry.mjs",
  target: "context.mjs",
  units: [2],
  importOrder: ["prepare.mjs", "runtime.mjs"],
};
const icon = { source: "entry.mjs", target: "icon.mjs", units: [3], importOrder: ["context.mjs", "runtime.mjs"] };

function split(name, moves, { source = entry, imports } = {}) {
  const root = process.env.TEST_TMPDIR;
  const log = path.join(root, `${name}.json`);
  const out = path.join(root, name);
  writeFileSync(log, JSON.stringify([{ op: "batch", moves, imports }]));
  const result = spawnSync(process.env.OPERATIONS, [source, log, out], { encoding: "utf8" });
  assert.ifError(result.error);
  return { out, status: result.status, stderr: result.stderr, verdict: JSON.parse(result.stdout) };
}

function observe(file) {
  const program = `
const entry = await import(${JSON.stringify(file)});
const { phases } = await import(${JSON.stringify(path.join(path.dirname(file), "runtime.mjs"))});
for (const phase of phases) console.log(phase);
const context = entry.readContext();
const icon = entry.readIcon();
console.log(JSON.stringify([Object.keys(entry), context.value, icon.context === context]));
context.value = "updated";
console.log(entry.readIcon().context.value);
if (entry.readTail) console.log(entry.readTail() === context.readTail());
`;
  const result = spawnSync(process.execPath, ["--input-type=module", "-e", program], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  return result.stdout;
}

test("phase imports keep startup call order and context object identity", () => {
  const { out, status, stderr, verdict } = split("ordered", [prepare, context, icon], {
    imports: { "entry.mjs": ["runtime.mjs", "context.mjs", "icon.mjs"] },
  });
  assert.equal(status, 0, JSON.stringify(verdict) + stderr);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["context.mjs", "entry.mjs", "icon.mjs", "prepare.mjs", "runtime.mjs"]);
  assert.match(readFileSync(path.join(out, "context.mjs"), "utf8"), /import "\.\/prepare\.mjs"/);
  const expected = 'configure\ncontext\nicon\n[["readContext","readIcon"],"configured",true]\nupdated\n';
  assert.equal(observe(entry), expected);
  assert.equal(observe(path.join(out, "entry.mjs")), expected);
});

test("refuse starting the context phase before the retained configuration", () => {
  const { out, status, verdict } = split("early-context", [{ ...context, importOrder: ["runtime.mjs"] }, icon], {
    imports: { "entry.mjs": ["runtime.mjs", "context.mjs", "icon.mjs"] },
  });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.refusal.scheduleFailure.pivotUnit, 2);
  assert.match(verdict.refusal.scheduleFailure.obligation, /unit 2 may throw ahead/);
  assert.equal(existsSync(out), false);

  const wrong = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reordered-"));
  const wrongEntry = path.join(wrong, "entry.mjs");
  copyFileSync(path.join(path.dirname(entry), "runtime.mjs"), path.join(wrong, "runtime.mjs"));
  writeFileSync(
    wrongEntry,
    readFileSync(entry, "utf8").replace(
      "configure();\nconst context = createContext();",
      "const context = createContext();\nconfigure();"
    )
  );
  const native = spawnSync(process.execPath, [wrongEntry], { encoding: "utf8" });
  assert.ifError(native.error);
  assert.equal(native.status, 1, native.stderr);
  assert.match(native.stderr, /RangeError: context factory ran before configuration/);
});

const continuation = path.join(path.dirname(entry), "continuation.mjs");
const cycle = [
  prepare,
  { ...context, units: [2, 3], importOrder: ["prepare.mjs", "runtime.mjs", "tail.mjs"] },
  { ...icon, units: [4] },
  { target: "tail.mjs", units: [5, 6], importOrder: ["icon.mjs", "runtime.mjs"] },
].map((move) => ({ ...move, source: "continuation.mjs" }));

test("entering a static import cycle through its continuation preserves initialization order", () => {
  const { out, status, stderr, verdict } = split("continuation-first", cycle, {
    source: continuation,
    imports: { "continuation.mjs": ["runtime.mjs", "tail.mjs", "context.mjs", "icon.mjs"] },
  });
  assert.equal(status, 0, JSON.stringify(verdict) + stderr);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const expected =
    'configure\ncontext\nicon\ncontinuation\n[["readContext","readIcon","readTail"],"configured",true]\nupdated\ntrue\n';
  assert.equal(observe(continuation), expected);
  assert.equal(observe(path.join(out, "continuation.mjs")), expected);
});

test("the same phase ownership fails from the wrong cycle entry", () => {
  const { out, status, verdict } = split("context-first", cycle, {
    source: continuation,
    imports: { "continuation.mjs": ["runtime.mjs", "context.mjs", "icon.mjs", "tail.mjs"] },
  });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.match(verdict.refusal.scheduleFailure.obligation, /before its initialization|may throw ahead/);
  assert.equal(existsSync(out), false);
});
