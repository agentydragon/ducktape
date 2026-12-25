import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const flag = "--static-import-meta-resolve";
const fixture = path.resolve(import.meta.dirname, "../../fixtures/cli/static_import_meta_resolve");

function run(entry, flags, expectedStatus, { config = "config.yaml", chunks = [] } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "static-import-meta-resolve-"));
  let source = path.join(fixture, entry);
  if (entry.endsWith(".mjs") && !existsSync(source)) {
    source = path.join(root, entry);
    copyFileSync(path.join(fixture, entry + ".txt"), source);
  }
  const out = path.join(root, "out");
  const result = spawnSync(
    process.env.DEBUNDLE,
    [
      "--equivalence-only",
      "--lower-all",
      ...flags,
      "--spec-config",
      path.join(fixture, config),
      "--modules-root",
      path.join(fixture, "modules"),
      "--chunk",
      `main=${entry}`,
      ...chunks.flatMap((chunk) => ["--chunk", chunk]),
      source,
      out,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  const verdict = JSON.parse(result.stdout);
  assert.equal(
    result.status,
    expectedStatus,
    JSON.stringify({ status: verdict.status, reason: verdict.reason, refusal: verdict.refusal }, null, 2) +
      result.stderr
  );
  return { out, verdict };
}

async function observe(api) {
  const NativeURL = URL;
  const calls = [];
  globalThis.URL = class RecordingURL extends NativeURL {
    constructor(input, base) {
      calls.push([input, base]);
      super(input, base);
    }
  };
  try {
    const result = await api.load();
    return { result, calls };
  } finally {
    globalThis.URL = NativeURL;
  }
}

test("opt-in relocation preserves nested literal import and original URL constructor argument", async () => {
  const { out, verdict } = run("entry.mjs", [flag, "--renames=off"], 0);
  assert.equal(verdict.staticImportMetaResolve, true);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.agreement, "all-budget-runs");
  assert.ok(verdict.modules.includes("main/location.mjs"), JSON.stringify(verdict.modules));
  const moved = readFileSync(path.join(out, "main/location.mjs"), "utf8");
  assert.match(moved, /import\.meta\.resolve\(/);
  assert.doesNotMatch(moved, /import\.meta\.url/);
  copyFileSync(
    path.resolve(import.meta.dirname, "../../fixtures/cli/static_import_meta_resolve/child.mjs"),
    path.join(out, "child.mjs")
  );
  const entry = path.join(out, "entry.mjs");
  const href = pathToFileURL(entry).href;
  const emitted = await observe(await import(href));
  // Load the original at the same URL in a fresh module registry.
  copyFileSync(path.join(fixture, "entry.mjs"), entry);
  const child = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `console.log(JSON.stringify(await (${observe})(await import(process.argv[1]))))`,
      href,
    ],
    { encoding: "utf8" }
  );
  assert.equal(child.status, 0, child.stderr);
  const original = JSON.parse(child.stdout);
  assert.deepEqual(original.calls, [["./child.mjs", href]]);
  assert.deepEqual(emitted.calls, original.calls);
  assert.deepEqual(emitted.result, original.result);
});

test("without the opt-in, moving a direct import.meta.url read is refused", () => {
  const { verdict } = run("entry.mjs", [], 1);
  assert.equal(verdict.status, "rejected");
});

test("another module's use of import.meta does not stop a read from moving", async () => {
  const { out } = run("entry-beside-leak.mjs", [flag, "--renames=off"], 0, {
    config: "config-beside-leak.yaml",
    chunks: ["metadata=leaks-metadata.mjs"],
  });
  assert.match(readFileSync(path.join(out, "main/location.mjs"), "utf8"), /import\.meta\.resolve\(/);
  copyFileSync(path.join(fixture, "child.mjs"), path.join(out, "child.mjs"));
  const entry = pathToFileURL(path.join(out, "entry-beside-leak.mjs")).href;
  const { result, calls } = await observe(await import(entry));
  assert.deepEqual(calls, [["./child.mjs", entry]]);
  assert.deepEqual(result, [new URL("./child.mjs", entry).href, "child module"]);
});

test("a promised import.meta.require beside the read does not stop it from moving", async () => {
  const promise = ["--host-promise", "import-meta-absolute-require"];
  const { out } = run("entry-beside-require.mjs", [flag, ...promise, "--renames=off"], 0);
  assert.match(readFileSync(path.join(out, "main/location.mjs"), "utf8"), /import\.meta\.resolve\(/);
  copyFileSync(path.join(fixture, "child.mjs"), path.join(out, "child.mjs"));
  const entry = pathToFileURL(path.join(out, "entry-beside-require.mjs")).href;
  const { result, calls } = await observe(await import(entry));
  assert.deepEqual(calls, [["./child.mjs", entry]]);
  assert.deepEqual(result, [new URL("./child.mjs", entry).href, "child module"]);
  const { verdict } = run("entry-beside-require.mjs", [flag, "--renames=off"], 1);
  assert.equal(verdict.status, "rejected");
});

for (const entry of [
  "entry-mutation.mjs",
  "entry-escape.mjs",
  "entry-leaks-beside-reader.mjs",
  "entry-computed.mjs",
  "entry-invalid.mjs",
]) {
  test(`opt-in refuses unsealed or unsupported import.meta syntax in ${entry}`, () => {
    const { verdict } = run(entry, [flag, "--renames=off"], 1);
    assert.equal(verdict.status, "rejected");
    assert.doesNotMatch(verdict.reason, /equivalence-only requires atomic file output/);
  });
}
