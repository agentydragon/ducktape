import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/dynamic_import");
const tmp = process.env.TEST_TMPDIR;

// Lazily load the module that imports the entry, mutate a live binding, then
// observe it from both sides.
const probe = `
const entry = await import(process.argv[1]);
const lazy = await entry.load();
const first = lazy.view();
entry.bump();
const second = lazy.view();
console.log(JSON.stringify({
  here: entry.here,
  limit: entry.limit,
  counters: [first.counter, second.counter, entry.counter],
  sameTable: second.table === entry.table,
  sameBump: second.bump === entry.bump,
  sameNamespace: (await entry.loadNamed("./lazy.mjs")) === lazy,
  described: await entry.describe("x"),
  missing: await entry.loadNamed("./missing.mjs").then(() => "loaded", (error) => error.code),
}));
`;

function observe(tree) {
  return execFileSync(
    process.execPath,
    ["--input-type=module", "-e", probe, pathToFileURL(path.join(tree, "entry.mjs"))],
    {
      encoding: "utf8",
    }
  );
}

function split(operations, out) {
  return spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], { encoding: "utf8" });
}

test("move units around pinned import() and import.meta units; the lazy module sees the same live bindings", () => {
  const out = path.join(tmp, "split");
  const result = split(path.join(fixture, "operations.json"), out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), [
    "entry.mjs",
    "limit.mjs",
    "shared.mjs",
    "state.mjs",
    "table.mjs",
  ]);
  assert.equal(existsSync(path.join(out, "lazy.mjs")), false);
  // The deployment serves the lazy module beside the output, unchanged.
  copyFileSync(path.join(fixture, "lazy.mjs"), path.join(out, "lazy.mjs"));
  const original = observe(fixture);
  assert.equal(
    original,
    "entry hello 3 entry.mjs 9\nlazy 0\n" +
      JSON.stringify({
        here: "entry.mjs",
        limit: 9,
        counters: [0, 1, 1],
        sameTable: true,
        sameBump: true,
        sameNamespace: true,
        described: "3:1:x",
        missing: "ERR_MODULE_NOT_FOUND",
      }) +
      "\n"
  );
  assert.equal(observe(out), original);
});

for (const [name, move, refusal] of [
  ["lazy loader", { units: [4] }, /unit 4 uses import\(\) or import\.meta and must stay/],
  ["async function with import()", { units: [5] }, /unit 5 uses import\(\) or import\.meta and must stay/],
  ["import.meta.url reader", { units: [7] }, /unit 7 uses import\(\) or import\.meta and must stay/],
  ["move into an existing lazy target", { units: [3], target: "lazy.mjs" }, /`lazy.mjs` already exists/],
]) {
  test(`refuse ${name} before publication`, () => {
    const operations = path.join(tmp, `${name}.json`);
    writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "moved.mjs", ...move }]));
    const out = path.join(tmp, `refused-${name}`);
    const result = split(operations, out);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, refusal);
    assert.equal(existsSync(out), false);
  });
}
