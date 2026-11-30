import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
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

function split(input, out, entry = "consumer.mjs") {
  return spawnSync(process.env.OPERATIONS, [path.join(input, entry), path.join(input, "operations.json"), out], {
    encoding: "utf8",
  });
}

test("move a private provider function while the original consumer observes the live export", async () => {
  const input = copyInput("source");
  // An unrelated sibling need not even parse.
  writeFileSync(path.join(input, "unreachable.mjs"), "this is invalid JavaScript");
  const out = path.join(tmp, "emitted");
  const result = split(input, out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.sort(), [
    "before.mjs",
    "consumer.mjs",
    "lib/api.mjs",
    "lib/provider.mjs",
    "shared/next-value.mjs",
  ]);
  for (const name of ["before.mjs", "consumer.mjs", "lib/api.mjs"]) {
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

test("a standalone input keeps the logical entry name from its operation", () => {
  const input = copyInput("singleton");
  const out = path.join(tmp, "emitted-singleton");
  const result = split(input, out, "lib/provider.mjs");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.sort(), ["lib/provider.mjs", "shared/next-value.mjs"]);
});

for (const [name, request, refusal] of [
  ["missing", "./missing.mjs", /ENOENT.*missing.mjs/],
  ["bare", "node:fs", /expected a relative module request/],
  ["file-url", "file:///outside.mjs", /expected a relative module request/],
  ["outside", "../outside.mjs", /import leaves the module tree/],
  ["directory", "./directory.mjs", /expected a regular module file/],
]) {
  test(`refuse a ${name} dependency before publication`, () => {
    const input = copyInput(name);
    mkdirSync(path.join(input, "directory.mjs"));
    writeFileSync(path.join(input, "before.mjs"), `import ${JSON.stringify(request)};\n`);
    const out = path.join(tmp, `refused-${name}`);
    const result = split(input, out);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, refusal);
    assert.equal(existsSync(out), false);
  });
}

test("refuse deferred loading and location access inside an otherwise unchanged module", () => {
  for (const [name, expression] of [
    ["dynamic", 'import("./extra.mjs")'],
    ["meta", "import.meta.url"],
  ]) {
    const input = copyInput(name);
    writeFileSync(path.join(input, "before.mjs"), `export function later() { return ${expression}; }\n`);
    const out = path.join(tmp, `refused-${name}`);
    const result = split(input, out);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      JSON.parse(result.stdout).reason,
      /before.mjs: graph extraction does not support dynamic import or import.meta/
    );
    assert.equal(existsSync(out), false);
  }
});
