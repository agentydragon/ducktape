import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const tmp = process.env.TEST_TMPDIR;

function run(name, source, operations, { flags = [], provider } = {}) {
  const root = mkdtempSync(path.join(tmp, `${name}-`));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  writeFileSync(log, JSON.stringify(operations));
  if (provider) writeFileSync(path.join(root, "provider.mjs"), provider);
  const result = spawnSync(process.env.OPERATIONS, [...flags, entry, log, out], { encoding: "utf8" });
  assert.ifError(result.error);
  return { entry, out, result };
}

test("retain an unresolved relative import in an uncalled function while moving another unit", () => {
  const source = `
const value = 6;
export function load() { return import("../outside.mjs"); }
console.log("value", value);
`;
  const { entry, out, result } = run(
    "deferred-import",
    source,
    [{ source: "entry.mjs", target: "value.mjs", units: [0] }],
    { flags: ["--placement-only"] }
  );

  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "value.mjs"]);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import\("\.\.\/outside\.mjs"\)/);
  assert.equal(
    execFileSync(process.execPath, [entry], { encoding: "utf8" }),
    execFileSync(process.execPath, [path.join(out, "entry.mjs")], { encoding: "utf8" })
  );
});

test("stop the reference run when an unresolved import request is reached", () => {
  const source = `
const value = 6;
const load = () => import("../outside.mjs");
load();
console.log("unreachable");
`;
  const { result } = run("reached-import", source, [{ source: "entry.mjs", target: "value.mjs", units: [0] }], {
    flags: ["--placement-only"],
  });

  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.deepEqual({ end: verdict.reference.end, cause: verdict.reference.cause }, { end: "stopped", cause: "model" });
  assert.match(verdict.reference.reason, /unresolved dynamic import .*outside\.mjs/);
  assert.equal(verdict.guarantees[0].coverage, "before-stop");
});

const emptyMap = ["--browser-empty-import-map"];

for (const graph of [false, true]) {
  test(`move a bare import with an empty browser import map (${graph ? "graph" : "standalone"})`, () => {
    const source = `${graph ? 'import "./provider.mjs";' : ""}
function load() { return import("@fixture/diagram"); }
export const visible = 2;
export { load };
`;
    const { out, result } = run(
      "bare-import",
      source,
      [{ source: "entry.mjs", target: "loaders/loader.mjs", units: [Number(graph)] }],
      { flags: emptyMap, provider: graph ? "export const dep = 1;" : undefined }
    );

    assert.equal(result.status, 0, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.browserEmptyImportMap, true);
    assert.match(readFileSync(path.join(out, "loaders/loader.mjs"), "utf8"), /import\("@fixture\/diagram"\)/);
    assert.doesNotMatch(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import\(/);
  });
}

test("stop the reference run when it reaches a bare request in the empty browser import map", () => {
  const { result } = run(
    "reached-bare-import",
    `
const load = () => import("@fixture/diagram");
load();
`,
    [{ source: "entry.mjs", target: "loaders/loader.mjs", units: [0] }],
    { flags: ["--placement-only", ...emptyMap] }
  );

  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /browser rejects bare dynamic import @fixture\/diagram/);
  assert.equal(verdict.guarantees[0].coverage, "before-stop");
});

for (const [name, request, flags] of [
  ["no deployment premise", 'import("@fixture/diagram")', []],
  ["import options", 'import("@fixture/diagram", {})', emptyMap],
  ["computed specifier", 'import("@fixture/" + "diagram")', emptyMap],
  ["URL", 'import("https://example.test/diagram.mjs")', emptyMap],
  ["relative path outside the input", 'import("../outside.mjs")', emptyMap],
]) {
  test(`refuse moving a location-sensitive closure with ${name}`, () => {
    const { result, out } = run(
      "refused-import",
      `export function load() { return ${request}; }`,
      [{ source: "entry.mjs", target: "loaders/loader.mjs", units: [0] }],
      { flags }
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, /uses import\(\) or import.meta and must stay/);
    assert.throws(() => readFileSync(path.join(out, "loaders/loader.mjs")), { code: "ENOENT" });
  });
}

function lazySource(request) {
  return `export const value = 6; export function load() { return import(${JSON.stringify(request)}); }`;
}

const move = { source: "entry.mjs", target: "part.mjs", units: [0] };

for (const [mode, operation] of [
  ["single", move],
  ["batch", { op: "batch", moves: [move] }],
]) {
  for (const request of [
    "./part.mjs",
    "./part.mjs?v",
    "./part.mjs#v",
    "./p%61rt.mjs",
    "./x/%2E%2e/p%61rt.mjs?x#y",
    ".//part.mjs",
    "./part.mjs ",
    "./pa\trt.mjs",
  ]) {
    test(`${mode} refuses creation of the resource requested by ${request}`, async () => {
      const { entry, out, result } = run("alias", lazySource(request), [operation]);
      const original = await import(entry);
      await assert.rejects(original.load(), { code: "ERR_MODULE_NOT_FOUND" });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      const verdict = JSON.parse(result.stdout);
      assert.equal(verdict.status, "rejected");
      assert.equal(verdict.mode, "certified-startup");
      assert.match(verdict.reason, /requested by import/);
      assert.equal(verdict.certificateStartup, undefined);
      assert.equal(existsSync(out), false);
    });
  }

  for (const request of ["./part.mjs%20", "./p%2561rt.mjs", "./part.mjs%3Fv", "./dir//../part.mjs"]) {
    test(`${mode} keeps distinct file request ${request}`, async () => {
      const { entry, out, result } = run("distinct", lazySource(request), [operation]);
      assert.equal(result.status, 0, result.stdout + result.stderr);
      const verdict = JSON.parse(result.stdout);
      assert.equal(verdict.status, "accepted");
      assert.equal(verdict.mode, "certified-startup");
      assert.equal(verdict.guarantee, "all-outcomes");
      assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
      assert.equal((await import(path.join(out, "part.mjs"))).value, 6);
      for (const file of [entry, path.join(out, "entry.mjs")]) {
        const api = await import(file);
        assert.equal(api.value, 6);
        await assert.rejects(api.load(), { code: "ERR_MODULE_NOT_FOUND" });
        assert.ok(readFileSync(file, "utf8").includes(JSON.stringify(request)));
      }
    });
  }
}

for (const request of ["./part.mjs%", "./part%GG.mjs", "./%ff.mjs", "./d%2fpart.mjs", "./d%5Cpart.mjs", "./p%00.mjs"]) {
  test(`refuse unsupported local file conversion ${request} without publishing`, () => {
    const { result, out } = run("invalid", lazySource(request), [move]);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.status, "rejected");
    assert.equal(existsSync(out), false);
  });
}
