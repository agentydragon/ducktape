import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { dump } from "../../translation/parser.mjs";

const fixtures = path.join(import.meta.dirname, "fixtures");
const tmp = process.env.TEST_TMPDIR;

async function runSplit(name, operations) {
  const fixture = path.join(fixtures, name);
  const source = path.join(fixture, "entry.mjs");
  const out = path.join(tmp, name);
  const result = execFileSync(process.env.OPERATIONS, [source, path.join(fixture, operations), out]);
  const verdict = JSON.parse(result);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes");

  const imports = Object.fromEntries(
    verdict.modules.map((file) => {
      const ast = dump(readFileSync(path.join(out, file), "utf8"));
      return [file, ast.body.filter((s) => s.type === "ImportDeclaration").map((s) => s.source.value)];
    })
  );
  const original = await import(pathToFileURL(source));
  const entry = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.deepEqual({ ...entry }, { ...original });
  return { out, imports, entry };
}

test("move helper into elements.mjs and import it back into the entry", async () => {
  const { out, imports, entry } = await runSplit("simple_move", "operation.json");
  assert.deepEqual(imports, { "entry.mjs": ["./elements.mjs"], "elements.mjs": [] });
  const elements = await import(pathToFileURL(path.join(out, "elements.mjs")));
  assert.deepEqual({ ...elements }, { helper: 7 });
  assert.deepEqual({ ...entry }, { result: 7 });
});

test("move a then b by original ordinal and execute the resulting dependency chain", async () => {
  const { imports, entry } = await runSplit("two_moves", "operations.json");
  assert.deepEqual(imports, { "entry.mjs": ["./b.mjs"], "b.mjs": ["./a.mjs"], "a.mjs": [] });
  assert.deepEqual({ ...entry }, { result: 7 });
});

test("refuse a stale second move before publishing any modules", () => {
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
  assert.match(refusal.reason, /operation 2: source unit 0 belongs to `a.mjs`/);
  assert.equal(existsSync(rejectedOut), false);
});
