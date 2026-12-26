import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

import { hostFlags } from "../../check_move.mjs";

const tmp = process.env.TEST_TMPDIR;

function run(name, source, operations, { flags = [], provider } = {}) {
  const root = mkdtempSync(path.join(tmp, `${name}-`));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  writeFileSync(log, JSON.stringify(operations));
  if (provider) writeFileSync(path.join(root, "provider.mjs"), provider);
  const result = spawnSync(process.env.DEBUNDLE, [...flags, entry, log, out], { encoding: "utf8" });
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
    [
      {
        source: "entry.mjs",
        target: "value.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["value.mjs"] },
      },
    ],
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
  const { result } = run(
    "reached-import",
    source,
    [
      {
        source: "entry.mjs",
        target: "value.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["value.mjs"] },
      },
    ],
    {
      flags: ["--placement-only"],
    }
  );

  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.deepEqual({ end: verdict.reference.end, cause: verdict.reference.cause }, { end: "stopped", cause: "model" });
  assert.match(verdict.reference.reason, /unresolved dynamic import .*outside\.mjs/);
  assert.equal(verdict.guarantees[0].coverage, "before-stop");
});

const diagram = hostFlags({ modules: ["@fixture/diagram"] });

for (const graph of [false, true]) {
  test(`move an import() of a host module (${graph ? "graph" : "standalone"})`, () => {
    const source = `${graph ? 'import "./provider.mjs";' : ""}
function load() { return import("@fixture/diagram"); }
export const visible = 2;
export { load };
`;
    const { out, result } = run(
      "bare-import",
      source,
      [
        {
          source: "entry.mjs",
          target: "loaders/loader.mjs",
          units: [Number(graph)],
          importOrder: [],
          imports: { "entry.mjs": graph ? ["provider.mjs", "loaders/loader.mjs"] : ["loaders/loader.mjs"] },
        },
      ],
      { flags: diagram, provider: graph ? "export const dep = 1;" : undefined }
    );

    assert.equal(result.status, 0, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.deepEqual(verdict.hostModules, ["@fixture/diagram"]);
    assert.match(readFileSync(path.join(out, "loaders/loader.mjs"), "utf8"), /import\("@fixture\/diagram"\)/);
    assert.doesNotMatch(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import\(/);
  });
}

test("stop the reference run when it reaches an import() of a host module", () => {
  const { result } = run(
    "reached-bare-import",
    `
const load = () => import("@fixture/diagram");
load();
`,
    [
      {
        source: "entry.mjs",
        target: "loaders/loader.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["loaders/loader.mjs"] },
      },
    ],
    { flags: ["--placement-only", ...diagram] }
  );

  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /import\(\)/);
  assert.equal(verdict.guarantees[0].coverage, "before-stop");
});

for (const [name, request, flags] of [
  ["no host section", 'import("@fixture/diagram")', []],
  ["another host module", 'import("@fixture/other")', diagram],
  ["import options", 'import("@fixture/diagram", {})', diagram],
  ["computed specifier", 'import("@fixture/" + "diagram")', diagram],
  ["URL", 'import("https://example.test/diagram.mjs")', diagram],
  ["relative path outside the input", 'import("../outside.mjs")', diagram],
]) {
  test(`refuse moving a location-sensitive closure with ${name}`, () => {
    const { result, out } = run(
      "refused-import",
      `export function load() { return ${request}; }`,
      [
        {
          source: "entry.mjs",
          target: "loaders/loader.mjs",
          units: [0],
          importOrder: [],
          imports: { "entry.mjs": ["loaders/loader.mjs"] },
        },
      ],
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

const part = { source: "entry.mjs", target: "part.mjs", units: [0], importOrder: [] };
const move = { ...part, imports: { "entry.mjs": ["part.mjs"] } };

for (const [mode, operation] of [
  ["single", move],
  ["batch", { op: "batch", moves: [part], imports: move.imports }],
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

  for (const request of [
    "./part.mjs%20",
    "./p%2561rt.mjs",
    "./part.mjs%3Fv",
    "./dir//../part.mjs",
    "../unknown/part.mjs",
  ]) {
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

for (const [mode, flags] of [
  ["strict", []],
  ["stand-in preview", ["--placement-only"]],
]) {
  test(`a dependency reserves its deferred file across a batch (${mode})`, () => {
    const source = 'import "./provider.mjs"; export const answer = 42;';
    const batch = {
      op: "batch",
      moves: [{ ...part, units: [1] }],
      imports: { "entry.mjs": ["provider.mjs", "part.mjs"] },
    };
    const provider = lazySource("./p%61rt.mjs?cache");
    const { result, out } = run("dependency", source, [batch], { flags, provider });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, /part\.mjs.*requested by import/);
    assert.equal(existsSync(out), false);
  });
}

test("keep-going rolls back a whole batch that would install a missing resource", async () => {
  const source = 'export const a = 1; export const b = 2; export function load() { return import("./part.mjs#v"); }';
  const first = { ...part, target: "first.mjs" };
  const bad = {
    op: "batch",
    moves: [first, { ...part, units: [1] }],
    imports: { "entry.mjs": ["first.mjs", "part.mjs"] },
  };
  const retry = { ...part, target: "pair.mjs", units: [0, 1], imports: { "entry.mjs": ["pair.mjs"] } };
  const { result, out } = run("partial", source, [bad, retry], { flags: ["--keep-going"] });
  assert.equal(result.status, 2, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, "partial");
  assert.deepEqual(verdict.accepted, [2]);
  assert.deepEqual(
    verdict.refused.map(({ operation }) => operation),
    [1]
  );
  assert.match(verdict.refused[0].reason, /part\.mjs.*requested by import/);
  for (const file of ["first.mjs", "part.mjs"]) assert.equal(existsSync(path.join(out, file)), false);
  const api = await import(path.join(out, "entry.mjs"));
  assert.equal(api.a + api.b, 3);
  await assert.rejects(api.load(), { code: "ERR_MODULE_NOT_FOUND" });
});

test("query and fragment keep distinct module identities on a shared resource", async () => {
  const source = `
    const value = 6;
    export { value };
    export function load() { return import("./provider.mjs?v"); }
    export function other() { return import("./provider.mjs#v"); }
  `;
  const provider = "export const token = {};";
  const { entry, out, result } = run("distinct", source, [move], { provider });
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
