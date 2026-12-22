import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
const probeLeaf = { target: "probe.mjs", importOrder: [], imports: { "entry.mjs": ["probe.mjs"] } };
function run(flags, operations, expectedExit, source) {
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-")), "out");
  const result = spawnSync(process.env.DEBUNDLE, [...flags, source, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

function operationsFile(unit, layout) {
  const file = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-ops-")), "operations.json");
  writeFileSync(file, JSON.stringify([{ source: "entry.mjs", units: [unit], ...layout }]));
  return file;
}

test("an unknown method can move into an imported leaf without a startup witness", async () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "opaque-method-"));
  const source = path.join(dir, "entry.mjs");
  const move = operationsFile(0, probeLeaf);
  writeFileSync(source, "const result = document.fooBar(123); export const answer = result;");
  for (const flag of ["--placement-only", "--host-promise", "--equivalence-only"])
    assert.equal(existsSync(run([flag], move, 1, source).out), false);
  const { verdict, out } = run([], move, 0, source);
  assert.equal(verdict.mode, "equivalence-only");
  assert.equal(verdict.agreement, "all-budget-runs");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "probe.mjs"]);

  const saved = Object.getOwnPropertyDescriptor(globalThis, "document");
  try {
    for (const raises of [false, true]) {
      // Fresh paths also reload the imported leaf.
      const split = raises ? run([], move, 0, source).out : out;
      const token = {};
      for (const file of [source, path.join(split, "entry.mjs")]) {
        const trace = [];
        const receiver = {
          get fooBar() {
            trace.push("get");
            return function (value) {
              assert.equal(this, receiver);
              trace.push(value);
              if (raises) throw token;
              return token;
            };
          },
        };
        Object.defineProperty(globalThis, "document", { configurable: true, value: receiver });
        const loaded = import(pathToFileURL(file).href + "?raises=" + raises);
        if (raises) await assert.rejects(loaded, (error) => error === token);
        else assert.equal((await loaded).answer, token);
        assert.deepEqual(trace, ["get", 123]);
      }
    }
  } finally {
    if (saved) Object.defineProperty(globalThis, "document", saved);
    else delete globalThis.document;
  }

  writeFileSync(source, "document.first(); const result = document.fooBar(123); export const answer = result;");
  const unsafe = run([], operationsFile(1, probeLeaf), 1, source);
  assert.equal(existsSync(unsafe.out), false);
});

test("equivalence-only refuses a weaker preview before publishing files", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "weak-proof-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "throw 17; const hidden = true;");
  const move = operationsFile(1, probeLeaf);
  const refused = run([], move, 1, source);
  assert.match(refused.verdict.reason, /all-outcomes/);
  assert.equal(existsSync(refused.out), false);
});

test("an opaque prefix prevents an otherwise exact exchange of closures", () => {
  for (const prefix of ["0;", "document.foo();"]) {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "swap-"));
    const source = path.join(dir, "entry.mjs");
    writeFileSync(source, prefix + "var a=x=>x, b=y=>y; export {a,b};");
    const move = operationsFile(0, { ...probeLeaf, units: [0, 2] });
    const { verdict, out } = run(["--report-exchanges"], move, prefix === "0;" ? 0 : 1, source);
    if (prefix === "0;") assert.equal(verdict.guarantee, "all-outcomes");
    else {
      assert.deepEqual(verdict.allOutcomesFailure.exchangeInventory.refusals[0], [1, 2]);
      assert(!existsSync(out));
    }
  }
});
