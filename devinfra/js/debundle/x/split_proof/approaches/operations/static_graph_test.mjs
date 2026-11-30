import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/static_graph");
const tmp = process.env.TEST_TMPDIR;

function copyInput(name) {
  const dir = path.join(tmp, name);
  cpSync(fixture, dir, { recursive: true, dereference: true });
  return dir;
}

function split(input, out) {
  return spawnSync(
    process.env.OPERATIONS,
    ["--graph", path.join(input, "graph.json"), path.join(input, "operations.json"), out],
    {
      encoding: "utf8",
    }
  );
}

test("move a private provider function while the original consumer observes the live export", async () => {
  const input = copyInput("source");
  const out = path.join(tmp, "emitted");
  const result = split(input, out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.sort(), [
    "before.mjs",
    "consumer.mjs",
    "lib/provider.mjs",
    "shared/next-value.mjs",
  ]);
  for (const name of ["before.mjs", "consumer.mjs"]) {
    assert.deepEqual(readFileSync(path.join(out, name)), readFileSync(path.join(input, name)));
  }
  const execute = (tree) => execFileSync(process.execPath, [path.join(tree, "consumer.mjs")], { encoding: "utf8" });
  const original = execute(input);
  assert.equal(
    original,
    "before provider\nprovider ready 0\nconsumer starts 0\nafter first call 3\nafter second call 6\n"
  );
  assert.equal(execute(out), original);
  const worker = await import(pathToFileURL(path.join(out, "shared/next-value.mjs")));
  assert.deepEqual(Object.keys(worker), ["nextValue"]);
  assert.equal(worker.nextValue(20), 23);
  const provider = await import(pathToFileURL(path.join(out, "lib/provider.mjs")));
  assert.deepEqual(Object.keys(provider), ["advance", "current"]);
});

test("refuse an original import cycle before publishing any files", () => {
  const input = copyInput("cycle");
  writeFileSync(path.join(input, "before.mjs"), 'import "./consumer.mjs";\n');
  const out = path.join(tmp, "refused-cycle");
  const result = split(input, out);
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /cyclic static module request/);
  assert.equal(existsSync(out), false);
});
