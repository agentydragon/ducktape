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

const piece = { source: "entry.mjs", target: "piece.mjs", units: [0] };
const lazy = (specifier) => `
  const value = 6;
  export function load() { return import(${JSON.stringify(specifier)}); }
  export { value };
`;

function refused({ out, result }, reason) {
  assert.equal(result.status, 1, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, reason);
  assert.equal(existsSync(out), false);
}

for (const request of ["./piece.mjs#v", "./piece.mjs?v", "./%70iece%2Emjs", "./lib/%2e./piece.mjs?x#y"]) {
  test(`do not install a missing lazy resource: ${request}`, async () => {
    const attempt = run("missing", lazy(request), [piece]);
    const api = await import(attempt.entry);
    await assert.rejects(api.load(), { code: "ERR_MODULE_NOT_FOUND" });
    refused(attempt, /piece\.mjs.*requested by import/);
    // Installing only the proposed file would change this same import to a success.
    writeFileSync(path.join(path.dirname(attempt.entry), piece.target), "export const value = 6;");
    assert.equal((await api.load()).value, 6);
  });
}

for (const batch of [false, true]) {
  test(`validate the output path before moving any unit (batch: ${batch})`, async () => {
    const source = "const value = 6; export { value };";
    const request = (move) => (batch ? { op: "batch", moves: [move] } : move);
    const bad = request({ ...piece, target: "piece.json" });
    const unsafe = request({ ...piece, target: "../piece.mjs" });
    const good = request(piece);
    for (const [op, reason] of [
      [bad, /\.mjs/],
      [unsafe, /unsafe output module path/],
    ]) {
      const attempt = run("invalid", source, [op]);
      refused(attempt, reason);
      assert.equal(JSON.parse(attempt.result.stdout).refusal.operation, 1);
    }
    const { result, out } = run("valid", source, [good]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal((await import(path.join(out, "entry.mjs"))).value, 6);
    assert.equal((await import(path.join(out, piece.target))).value, 6);

    const partial = run("partial", source, [bad, good], { flags: ["--keep-going"] });
    assert.equal(partial.result.status, 2, partial.result.stdout + partial.result.stderr);
    const verdict = JSON.parse(partial.result.stdout);
    assert.equal(verdict.status, "partial");
    assert.deepEqual(verdict.accepted, [2]);
    assert.deepEqual(
      verdict.refused.map(({ operation, request }) => [operation, request]),
      [[1, bad]]
    );
    assert.match(verdict.refused[0].reason, /\.mjs/);
    assert.equal(existsSync(path.join(partial.out, "piece.json")), false);
    assert.equal((await import(path.join(partial.out, "entry.mjs"))).value, 6);
  });
}

test("a dependency reserves its lazy resources across a batch", () => {
  const move = { ...piece, units: [1] };
  const attempt = run(
    "dependency",
    'import "./provider.mjs"; export const answer = 42;',
    [{ op: "batch", moves: [move] }],
    {
      provider: lazy("./piece.mjs?cache"),
    }
  );
  refused(attempt, /piece\.mjs.*requested by import/);
});

test("an unrelated target preserves the missing resource after splitting", async () => {
  const { entry, out, result } = run("neighbor", lazy("./piece.mjs%20?v"), [piece]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal((await import(path.join(out, piece.target))).value, 6);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(file);
    assert.equal(api.value, 6);
    await assert.rejects(api.load(), { code: "ERR_MODULE_NOT_FOUND" });
  }
});

for (const request of ["./a%2fpiece.mjs", "./%2570iece.mjs", "./%zz.mjs", "../unknown/piece.mjs", ".\\piece.mjs"]) {
  test(`refuse ambiguous resource: ${request}`, () => {
    refused(run("alias", lazy(request), [piece]), /unsupported dynamic import resource alias/);
  });
}

test("query and fragment keep distinct module identities on a shared resource", async () => {
  const source = `
    const value = 6;
    export { value };
    export function load() { return import("./provider.mjs?one"); }
    export function other() { return import("./provider.mjs#two"); }
  `;
  const provider = "export const token = {};";
  const { entry, out, result } = run("distinct", source, [piece], { provider });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  // Deployment serves unchanged lazy resources alongside the emitted tree.
  writeFileSync(path.join(out, "provider.mjs"), provider);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(file);
    const first = await api.load();
    assert.equal(first.token, (await api.load()).token);
    assert.notEqual(first.token, (await api.other()).token);
  }
});
