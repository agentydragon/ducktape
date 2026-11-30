// Replay the first upstream-file recovery attempt on each full package entry.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { build } from "esbuild";

const require = createRequire(import.meta.url);
const [output] = process.argv.slice(2);
if (!output || !path.isAbsolute(output)) throw new Error("supply a fresh absolute output directory");
mkdirSync(output);

async function replay(name, source, expectedHash, observe) {
  // A bundle change requires reviewing the ordinal-to-upstream-file mapping.
  assert.equal(createHash("sha256").update(source).digest("hex"), expectedHash, name);
  const dir = path.join(output, name);
  mkdirSync(dir);
  const entry = path.join(dir, "entry.mjs");
  writeFileSync(entry, source);
  const original = observe(await import(pathToFileURL(entry)));
  const operations = fileURLToPath(new URL(name + ".json", import.meta.url));
  const out = path.join(dir, "split");
  const run = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  console.log(name, verdict);
  if (verdict.status === "rejected") {
    assert.equal(run.status, 1, run.stderr);
    assert.equal(existsSync(out), false);
    process.exitCode = 1;
    return;
  }
  assert.equal(verdict.status, "accepted");
  assert.equal(run.status, 0, run.stderr);
  assert.deepEqual(observe(await import(pathToFileURL(path.join(out, "entry.mjs")))), original);
}

const parser = readFileSync(fileURLToPath(import.meta.resolve("acorn")), "utf8");
await replay("acorn", parser, "76254fc76529713b4dfd2532972d17a991ffd9aafeebb1f977445b5506b9fb0b", (api) => {
  // U+1D7CE is valid in the continuation of an identifier.
  const binding = api.parse("let a𝟎 = 1", { ecmaVersion: 2022 }).body[0].declarations[0].id.name;
  assert.equal(binding, "a𝟎");
  return Object.keys(api);
});

const entry = require.resolve("semver");
const bundle = await build({
  absWorkingDir: path.dirname(entry),
  entryPoints: [path.basename(entry)],
  bundle: true,
  format: "esm",
  platform: "node",
  target: "es2022",
  write: false,
});
await replay(
  "semver",
  bundle.outputFiles[0].text,
  "6ee45bde19d9aea79d4614e4cba31a7cad27dabf3b93d418803593ca65789d4e",
  ({ default: api }) => {
    assert.equal(api.SEMVER_SPEC_VERSION, "2.0.0");
    assert.equal(api.satisfies("2.4.1", "^2.3.0"), true);
    assert.equal(api.satisfies("3.0.0", "^2.3.0"), false);
    return Object.keys(api).sort();
  }
);
