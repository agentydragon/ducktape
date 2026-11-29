import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { parse } from "acorn";
import { generate } from "astring";

const root = process.env.TEST_TMPDIR;
const splitter = process.env.LOWERSPLIT;
assert(root);
assert(splitter);

function fixture(name, file) {
  return fileURLToPath(new URL("fixtures/retained_remainder/" + name + "/" + file, import.meta.url));
}

function check(name, out, { prefix = "", checkOutput = false } = {}) {
  const result = spawnSync(
    splitter,
    [
      fixture(name, prefix + "deployment.json"),
      out,
      "--certificate",
      fixture(name, prefix + "certificate.json"),
      "--require",
      "all-outcomes",
      ...(checkOutput ? ["--check-output"] : []),
    ],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  const log = result.stdout + result.stderr;
  assert(result.stdout, log);
  return { verdict: JSON.parse(result.stdout), exitCode: result.status, log };
}

function observe(file) {
  // Keep console output on stdout and record the import outcome separately.
  const probe = [
    "try {",
    "  const namespace = await import(process.argv[1]);",
    "  process.stderr.write(JSON.stringify({ exports: { ...namespace } }));",
    "} catch (error) {",
    "  process.stderr.write(JSON.stringify({ error: error.name }));",
    "}",
  ].join("\n");
  const result = spawnSync(process.execPath, ["--input-type=module", "-e", probe, pathToFileURL(file).href], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  return { output: result.stdout, ...JSON.parse(result.stderr) };
}

function requireCertified(result) {
  assert.equal(result.exitCode, 0, result.log);
  assert.equal(result.verdict.status, "certified", result.log);
  assert.equal(result.verdict.guarantee, "all-outcomes", result.log);
  assert.equal(result.verdict.every_ending_matches, true, result.log);
}

function requireRejected(result) {
  assert.equal(result.exitCode, 1, result.log);
  assert.equal(result.verdict.status, "rejected", result.log);
  assert.equal(result.verdict.reason_code, "certificate_rejected", result.log);
}

for (const [name, files, expected] of [
  ["basic", ["entry.mjs", "worker.mjs"], { output: "count 7\n", exports: { result: 7 } }],
  ["long", ["derived.mjs", "entry.mjs", "values.mjs"], { output: "summary 16\n", exports: { result: 16, scale: 8 } }],
  ["throwing", ["entry.mjs", "worker.mjs"], { output: "before initializer 7\n", error: "ReferenceError" }],
]) {
  const original = observe(fixture(name, "source.mjs"));
  assert.deepEqual(original, expected);
  const out = path.join(root, name);
  requireCertified(check(name, out));
  assert.deepEqual(readdirSync(out).sort(), files);
  requireCertified(check(name, out, { checkOutput: true }));
  assert.deepEqual(observe(path.join(out, "entry.mjs")), original);
}

const basicOut = path.join(root, "basic");
const basicEntry = path.join(basicOut, "entry.mjs");
const baselineObservation = observe(basicEntry);
const ast = parse(readFileSync(basicEntry, "utf8"), { ecmaVersion: "latest", sourceType: "module" });
const worker = ast.body.find((node) => node.type === "ImportDeclaration" && node.source.value === "./worker.mjs");
assert(worker);
const count = worker.specifiers.find((specifier) => specifier.imported.name === "count");
assert(count);
assert.equal(count.local.name, "count");
count.imported = { ...count.imported, name: "peer" };
const tampered = generate(ast);
writeFileSync(basicEntry, tampered);
// The file still runs and reports the same value, but reads a different cell.
assert.deepEqual(observe(basicEntry), baselineObservation);
const retargeted = check("basic", basicOut, { checkOutput: true });
requireRejected(retargeted);
assert.match(retargeted.verdict.reason, /differs from its generated ESTree/);
assert.equal(readFileSync(basicEntry, "utf8"), tampered);

// One alternate plan moves an effect without reordering the source. The
// other moves an abrupt initialization before the retained console output.
for (const [name, prefix] of [
  ["basic", "effect-"],
  ["throwing", "reordered-"],
]) {
  const out = path.join(root, prefix + "rejected");
  requireRejected(check(name, out, { prefix }));
  assert(!existsSync(out));
}

// The retained callable writes a module binding. After extraction that name
// would be bound by an import, which is read-only.
const { run } = await import(pathToFileURL(fixture("opaque_write", "source.mjs")));
assert.equal(run(), 2);
const opaqueOut = path.join(root, "opaque-write");
const capturedWrite = check("opaque_write", opaqueOut);
requireRejected(capturedWrite);
assert.match(capturedWrite.verdict.reason, /assignment to imported binding seed/);
assert(!existsSync(opaqueOut));
