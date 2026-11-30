import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { dump } from "../../translation/parser.mjs";

const fixtures = path.join(import.meta.dirname, "fixtures");
const tmp = process.env.TEST_TMPDIR;

async function checkSplit(name, operations, dependencies) {
  const fixture = path.join(fixtures, name);
  const source = path.join(fixture, "entry.mjs");
  const out = path.join(tmp, name);
  const result = execFileSync(process.env.OPERATIONS, [source, path.join(fixture, operations), out]);
  const verdict = JSON.parse(result);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), Object.keys(dependencies).toSorted());
  for (const [file, imports] of Object.entries(dependencies)) {
    const ast = dump(readFileSync(path.join(out, file), "utf8"));
    assert.deepEqual(
      ast.body.filter((s) => s.type === "ImportDeclaration").map((s) => s.source.value),
      imports,
      file
    );
  }
  const original = await import(pathToFileURL(source));
  const moved = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.deepEqual({ ...moved }, { ...original });
  assert.deepEqual({ ...moved }, { result: 7 });
  return out;
}

const simple = await checkSplit("simple_move", "operation.json", {
  "entry.mjs": ["./elements.mjs"],
  "elements.mjs": [],
});
assert.deepEqual({ ...(await import(pathToFileURL(path.join(simple, "elements.mjs")))) }, { helper: 7 });

await checkSplit("two_moves", "operations.json", {
  "entry.mjs": ["./b.mjs"],
  "b.mjs": ["./a.mjs"],
  "a.mjs": [],
});

// Reusing ordinal 0 from the entry after moving it must refuse the whole log.
const fixture = path.join(fixtures, "two_moves");
const moves = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
moves[1].units = [0];
const invalid = path.join(tmp, "stale.json");
writeFileSync(invalid, JSON.stringify(moves));
const rejectedOut = path.join(tmp, "rejected");
const rejected = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), invalid, rejectedOut], {
  encoding: "utf8",
});
assert.equal(rejected.status, 1, rejected.stderr);
const refusal = JSON.parse(rejected.stdout);
assert.equal(refusal.status, "rejected");
assert.match(refusal.reason, /operation 2:/);
assert.equal(existsSync(rejectedOut), false);
