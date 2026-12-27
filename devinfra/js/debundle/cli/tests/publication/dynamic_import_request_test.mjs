import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runDebundle } from "../../check_move.mjs";
import { chunkImport, moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const tmp = process.env.TEST_TMPDIR;
function run(
  name,
  source,
  {
    members = ["value"],
    flags = [],
    provider,
    includeProviderChunk = Boolean(provider),
    hostModules = [],
    target = "part",
  } = {}
) {
  const root = mkdtempSync(path.join(tmp, `${name}-`));
  const entry = path.join(root, "entry.mjs");
  writeFileSync(entry, source);
  if (provider) writeFileSync(path.join(root, "provider.mjs"), provider);
  const providerChunk = includeProviderChunk
    ? [{ id: "provider", file: "provider.mjs", roots: [], importOrder: [], imports: [] }]
    : [];
  const chunks = [
    {
      id: "main",
      file: "entry.mjs",
      roots: ["main"],
      importOrder: [target],
      imports: [...(includeProviderChunk ? [chunkImport("provider")] : []), moduleImport(target)],
    },
    ...providerChunk,
  ];
  const authored = writePublicationSpec(root, {
    host: hostModules.length ? { modules: hostModules } : undefined,
    chunks,
    modules: [{ root: "main", name: target, members, imports: [] }],
  });
  const out = path.join(root, "out");
  const result = runDebundle([...flags, ...authored.args(out)]);
  return { entry, out, result };
}

test("retain an unresolved relative import in an uncalled function while moving another binding", () => {
  const source = `
const value = 6;
export function load() { return import("../outside.mjs"); }
console.log("value", value);
`;
  const { entry, out, result } = run("deferred-import", source, { flags: ["--placement-only"] });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "main/part.mjs"]);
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
  const { result } = run("reached-import", source, { flags: ["--placement-only"] });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.deepEqual({ end: verdict.reference.end, cause: verdict.reference.cause }, { end: "stopped", cause: "model" });
  assert.match(verdict.reference.reason, /unresolved dynamic import .*outside\.mjs/);
  assert.equal(verdict.guarantees[0].coverage, "before_stop");
});

const diagram = ["@fixture/diagram"];

for (const graph of [false, true]) {
  test(`move an import() of a host module (${graph ? "graph" : "standalone"})`, () => {
    const source = `${graph ? 'import "./provider.mjs";' : ""}
function load() { return import("@fixture/diagram"); }
export const visible = 2;
export { load };
`;
    const { out, result } = run("bare-import", source, {
      members: ["load"],
      target: "loaders/loader",
      provider: graph ? "export const dep = 1;" : undefined,
      hostModules: diagram,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.deepEqual(verdict.hostModules, diagram);
    assert.match(readFileSync(path.join(out, "main/loaders/loader.mjs"), "utf8"), /import\("@fixture\/diagram"\)/);
    assert.doesNotMatch(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import\(/);
  });
}

test("stop the reference run when it reaches an import() of a host module", () => {
  const { result } = run(
    "reached-bare-import",
    `const load = () => import("@fixture/diagram");
load();`,
    { members: ["load"], flags: ["--placement-only"], hostModules: diagram }
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /import\(\)/);
  assert.equal(verdict.guarantees[0].coverage, "before_stop");
});

for (const [name, request, hostModules] of [
  ["no host section", 'import("@fixture/diagram")', []],
  ["another host module", 'import("@fixture/other")', diagram],
  ["import options", 'import("@fixture/diagram", {})', diagram],
  ["computed specifier", 'import("@fixture/" + "diagram")', diagram],
  ["URL", 'import("https://example.test/diagram.mjs")', diagram],
  ["relative path outside the input", 'import("../outside.mjs")', diagram],
]) {
  test(`refuse moving a location-sensitive closure with ${name}`, () => {
    const { result, out } = run("refused-import", `export function load() { return ${request}; }`, {
      members: ["load"],
      target: "loaders/loader",
      hostModules,
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, /uses import\(\) or import\.meta and must stay/);
    assert.equal(existsSync(out), false);
  });
}

function lazySource(request) {
  return `export const value = 6; export function load() { return import(${JSON.stringify(request)}); }`;
}

const partMember = ["value"];

for (const request of [
  "./main/part.mjs",
  "./main/part.mjs?v",
  "./main/part.mjs#v",
  "./main/p%61rt.mjs",
  "./main/x/%2E%2e/p%61rt.mjs?x#y",
  "./main//part.mjs",
  "./main/part.mjs ",
  "./main/pa\trt.mjs",
]) {
  test(`refuse creation of the resource requested by ${request}`, async () => {
    const { entry, out, result } = run("alias", lazySource(request), { members: partMember });
    await assert.rejects((await import(entry)).load(), { code: "ERR_MODULE_NOT_FOUND" });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.mode, "certified_startup");
    assert.match(verdict.reason, /requested by import/);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  });
}

for (const request of [
  "./main/part.mjs%20",
  "./main/p%2561rt.mjs",
  "./main/part.mjs%3Fv",
  "./main/dir//../part.mjs",
  "../unknown/part.mjs",
]) {
  test(`keeps distinct file request ${request}`, async () => {
    const { entry, out, result } = run("distinct", lazySource(request), { members: partMember });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.status, "accepted");
    assert.equal(verdict.mode, "certified_startup");
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal((await import(pathToFileURL(path.join(out, "main/part.mjs")))).value, 6);
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      const api = await import(pathToFileURL(file));
      assert.equal(api.value, 6);
      await assert.rejects(api.load(), { code: "ERR_MODULE_NOT_FOUND" });
      assert.ok(readFileSync(file, "utf8").includes(JSON.stringify(request)));
    }
  });
}

for (const request of [
  "./main/part.mjs%",
  "./main/part%GG.mjs",
  "./main/%ff.mjs",
  "./main/d%2fpart.mjs",
  "./main/d%5Cpart.mjs",
  "./main/p%00.mjs",
]) {
  test(`refuse unsupported local file conversion ${request} without publishing`, () => {
    const { result, out } = run("invalid", lazySource(request), { members: partMember });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.equal(JSON.parse(result.stdout).status, "rejected");
    assert.equal(existsSync(out), false);
  });
}

test("a dependency reserves a deferred file across an authored layout", () => {
  for (const flags of [[], ["--placement-only"]]) {
    const source = 'import "./provider.mjs"; export const answer = 42;';
    const provider = 'export function load() { return import("./main/p%61rt.mjs?cache"); }';
    const { out, result } = run("dependency", source, { members: ["answer"], flags, provider });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, /main\/part\.mjs.*requested by import/);
    assert.equal(existsSync(out), false);
  }
});

test("query and fragment keep distinct module identities on a shared resource", async () => {
  const source = `
const value = 6;
export { value };
export function load() { return import("./provider.mjs?v"); }
export function other() { return import("./provider.mjs#v"); }
`;
  const provider = "export const token = {};";
  const { entry, out, result } = run("distinct", source, {
    members: partMember,
    provider,
    includeProviderChunk: false,
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  writeFileSync(path.join(path.dirname(entry), "provider.mjs"), provider);
  writeFileSync(path.join(out, "provider.mjs"), provider);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    const first = await api.load();
    assert.equal(first.token, (await api.load()).token);
    assert.notEqual(first.token, (await api.other()).token);
  }
});
