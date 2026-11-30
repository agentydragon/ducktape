import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixtures = path.join(import.meta.dirname, "fixtures");
const tmp = process.env.TEST_TMPDIR;

function copyInput(name, fixture = "static_graph") {
  const dir = path.join(tmp, name);
  cpSync(path.join(fixtures, fixture), dir, { recursive: true, dereference: true });
  return dir;
}

function split(input, out, entry = "consumer.mjs") {
  return spawnSync(process.env.OPERATIONS, [path.join(input, entry), path.join(input, "operations.json"), out], {
    encoding: "utf8",
  });
}

test("split a provider, an importer and its worker while the original consumer observes the live export", async () => {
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
    "shared/advance.mjs",
    "shared/next-value.mjs",
    "shared/tick.mjs",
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
  const api = await import(pathToFileURL(path.join(out, "lib/api.mjs")));
  const advanceWorker = await import(pathToFileURL(path.join(out, "shared/advance.mjs")));
  assert.strictEqual(api.advance, advanceWorker.advance);
  assert.deepEqual(Object.keys(api), ["advance", "current"]);
  const provider = await import(pathToFileURL(path.join(out, "lib/provider.mjs")));
  assert.deepEqual(Object.keys(provider), ["advance", "current"]);
});

test("split a relative .js provider under an ESM package scope", async () => {
  const packageDir = path.join(tmp, "esm-package");
  mkdirSync(packageDir);
  writeFileSync(path.join(packageDir, "package.json"), '{"type":"module"}');
  const input = copyInput("esm-package/input", "js_graph");
  const out = path.join(packageDir, "emitted");
  const result = split(input, out, "entry.js");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.sort(), ["entry.js", "provider.js", "seed.mjs"]);
  const observe = (tree) => import(pathToFileURL(path.join(tree, "entry.js")));
  assert.equal((await observe(input)).result, 42);
  assert.equal((await observe(out)).result, 42);
});

for (const [name, change, refusal] of [
  ["empty-log", () => [], /expected at least one move/],
  ["bare-move-object", ([first]) => first, /expected a JSON array of moves/],
  [
    "stale-owner",
    (requests) => [...requests, { source: "lib/api.mjs", target: "stale.mjs", units: [1] }],
    /operation 4: lib\/api.mjs: source unit 1 belongs to `shared\/tick.mjs`/,
  ],
  [
    "introduced-cycle",
    ([first, second, third]) => [first, { ...second, units: [0], importOrder: ["lib/api.mjs"] }, third],
    /operation 2: cyclic static module request/,
  ],
  [
    "writer-left-behind",
    ([first]) => [{ ...first, units: [1] }],
    /operation 1: .*assignment to imported binding current/,
  ],
]) {
  test(`refuse ${name} before publication`, () => {
    const input = copyInput(name);
    const log = path.join(input, "operations.json");
    writeFileSync(log, JSON.stringify(change(JSON.parse(readFileSync(log)))));
    const out = path.join(tmp, `refused-${name}`);
    const result = split(input, out);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, refusal);
    assert.equal(existsSync(out), false);
  });
}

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
  const requests = JSON.parse(readFileSync(path.join(input, "operations.json")));
  writeFileSync(path.join(input, "operations.json"), JSON.stringify([requests[0]]));
  const out = path.join(tmp, "emitted-singleton");
  const result = split(input, out, "lib/provider.mjs");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.sort(), ["lib/provider.mjs", "shared/next-value.mjs"]);
});

for (const [name, request, refusal] of [
  ["missing", "./missing.js", /ENOENT.*missing.js/],
  ["bare", "node:fs", /expected a relative module request/],
  ["file-url", "file:///outside.mjs", /expected a relative module request/],
  ["outside", "../outside.js", /import leaves the module tree/],
  ["directory", "./directory.js", /expected a regular module file/],
  ["query", "./provider.js?load", /expected a module filename/],
  ["commonjs-extension", "./provider.cjs", /expected a local .mjs or .js dependency/],
]) {
  test(`refuse a ${name} dependency before publication`, () => {
    const input = copyInput(name);
    mkdirSync(path.join(input, "directory.js"));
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
