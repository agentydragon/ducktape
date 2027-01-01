import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { compare } from "./compare.mjs";

const entry = "entry.mjs";
const vendor = "vendor.mjs";

test("compare certified and equivalence-only outputs with and without frame maps", () => {
  const input = mkdtempSync(path.join(process.env.TEST_TMPDIR, "input-"));
  const source = path.join(input, entry);
  writeFileSync(source, "const first = 5; const second = 9; export const result = first + second;");
  writeFileSync(path.join(input, "js-files.txt"), entry + "\n");
  function publish(name, owners, flags) {
    const modules = path.join(input, name);
    mkdirSync(modules);
    const config = path.join(input, name + ".yaml");
    writeFileSync(
      config,
      `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: ${JSON.stringify(owners)}}
chunk_imports: {main: ${JSON.stringify(owners.map((module) => ({ module })))}}
`
    );
    for (const owner of owners) {
      writeFileSync(
        path.join(modules, owner + ".yaml"),
        `imports: []
members: [{selector: {binding: {name: ${owner}}}}]
`
      );
    }
    const out = path.join(input, name + "-out");
    const report = path.join(input, name + ".json");
    writeFileSync(
      report,
      execFileSync(process.env.DEBUNDLE, [
        ...flags,
        "--spec-config",
        config,
        "--modules-root",
        modules,
        "--chunk",
        "main=entry.mjs",
        source,
        out,
      ])
    );
    return [report, out];
  }
  const before = publish("both", ["first", "second"], ["--frame-map"]);
  const after = publish("one", ["first"], ["--equivalence-only"]);
  const args = [...before, ...after, "--after-input", input];
  const result = JSON.parse(execFileSync(process.env.COMPARE, args, { encoding: "utf8" }));
  assert.deepEqual(result.ownerChanges, [
    {
      source: entry,
      unit: 1,
      before: { chunk: "main", owner: "second", target: "main/second.mjs" },
      after: null,
    },
  ]);
  assert.deepEqual(result.lostClaims, [{ ...result.ownerChanges[0], bindings: ["second"] }]);
  assert.deepEqual(result.isolationRegressions, []);
  assert.equal(result.sizes.before.count, 3);
  assert.equal(result.sizes.after.count, 2);
  writeFileSync(source, "export const result = 15;");
  assert.throws(() => execFileSync(process.env.COMPARE, args, { stdio: "pipe" }), /different input/);
});

function move(owner, units, members = {}, source = entry) {
  const chunk = source === entry ? "main" : "lib";
  return { source, chunk, owner, target: `${chunk}/${owner}.mjs`, units, members };
}

// Exercise the report reader independently of which layouts the planner picks.
function publication(moves, modules, { residualUnits = [], privateHelpers = [] } = {}) {
  const out = mkdtempSync(path.join(process.env.TEST_TMPDIR, "compare-"));
  const digest = (text) => createHash("sha256").update(text).digest("hex");
  const outputs = {};
  const sources = {};
  const files = { [entry]: "", ...modules };
  for (const { source, target } of moves) {
    sources[source] = digest("original " + source);
    files[target] ??= "";
  }
  for (const [file, text] of Object.entries(files)) {
    mkdirSync(path.dirname(path.join(out, file)), { recursive: true });
    writeFileSync(path.join(out, file), text);
    if (Object.hasOwn(sources, file) || moves.some((m) => m.target === file)) outputs[file] = digest(text);
  }
  const chunks = [{ file: entry, chunk: "main", residualUnits, privateHelpers }];
  if (vendor in files) chunks.push({ file: vendor, chunk: "lib", residualUnits: [], privateHelpers: [] });
  const verdict = {
    status: "accepted",
    scope: "files",
    mode: "equivalence-only",
    entry,
    modules: Object.keys(files),
    moves,
    layoutDecisions: { chunks },
    frameMap: { sources, outputs },
  };
  return { verdict, out };
}

test("compare source-local units, preserve renamed claims and distinguish helpers and residuals", () => {
  const before = publication(
    [
      move("old", [0, 1, 2], { 0: { a: "first", b: "second" } }),
      move("rest", [3, 4, 5], { 4: { helper: "helper" } }),
      move("shared", [0], {}, vendor),
    ],
    { [vendor]: "" },
    { residualUnits: [5] }
  );
  const after = publication(
    [
      move("new", [0, 2, 6], { 0: { a: "renamed" } }),
      move("rest", [3, 4], { 4: { helper: "helper" } }),
      move("shared", [0], {}, vendor),
    ],
    { [vendor]: "" },
    { residualUnits: [1, 3, 5], privateHelpers: [{ unit: 4, binding: "helper", owner: "rest" }] }
  );
  const result = compare(before, after);
  assert.deepEqual(
    result.ownerChanges.map(({ source, unit, before, after }) => [source, unit, before?.owner, after?.owner]),
    [
      [entry, 0, "old", "new"],
      [entry, 1, "old", undefined],
      [entry, 2, "old", "new"],
      [entry, 5, "rest", undefined],
      [entry, 6, undefined, "new"],
    ]
  );
  assert.deepEqual(
    result.lostClaims.map(({ unit, bindings }) => [unit, bindings]),
    [
      [0, ["b"]],
      [1, []],
      [3, []],
      [4, ["helper"]],
    ]
  );
  assert.equal(result.files.find(({ file }) => file === "main/old.mjs").after, null);
  assert.equal(result.files.find(({ file }) => file === "main/new.mjs").before, null);
});

test("shortest static paths include re-exports and side-effect imports through cycles", () => {
  const moves = ["one", "two", "three", "four", "already"].map((owner, unit) => move(owner, [unit]));
  const common = {
    [vendor]: "export const value = 42;",
    [entry]: 'import "./main/one.mjs";',
    "main/one.mjs": 'export * from "./two.mjs";',
    "main/two.mjs": 'import "./one.mjs";',
    "main/three.mjs": 'export { value } from "./four.mjs";',
    "main/four.mjs": "export const value = 42;",
    "main/already.mjs": 'import "../entry.mjs";',
  };
  const before = publication(moves, {
    ...common,
    "main/two.mjs": `// import "../entry.mjs";
      const text = 'export * from "../vendor.mjs"';
      import("../entry.mjs");`,
  });
  const after = publication(moves, {
    ...common,
    "main/two.mjs": 'import "./one.mjs"; import /* edge */ "../entr\\u0079.mjs";',
    "main/four.mjs": 'export { value } from "../vendor.mjs";',
  });
  assert.deepEqual(compare(before, after).isolationRegressions, [
    ["main/one.mjs", "main/two.mjs", entry],
    ["main/two.mjs", entry],
  ]);
  assert.deepEqual(compare(before, after, [vendor]).isolationRegressions, [
    ["main/four.mjs", vendor],
    ["main/one.mjs", "main/two.mjs", entry],
    ["main/three.mjs", "main/four.mjs", vendor],
    ["main/two.mjs", entry],
  ]);
  assert.throws(() => compare(before, after, ["missing.mjs"]), /unknown entry or vendor/);
});

test("size distribution counts UTF-8 bytes, physical lines and empty files", () => {
  const sample = publication([move("one", [0]), move("two", [1])], {
    [entry]: "// é\r\n// x",
    "main/one.mjs": "42;\n",
  });
  const result = compare(sample, sample);
  assert.deepEqual(result.sizes.before, {
    count: 3,
    totalBytes: 15,
    bytes: { min: 0, p50: 4, p90: 11, max: 11 },
    lines: { min: 0, p50: 1, p90: 2, max: 2 },
  });
});

test("reject previews, stale output, different source graphs and ambiguous ownership", () => {
  const baseline = publication([move("api", [0])], { [vendor]: "" });
  for (const fields of [
    { status: "provisional" },
    { status: "partial" },
    { mode: "placement-only" },
    { scope: "ast" },
  ]) {
    assert.throws(
      () => compare(baseline, { ...baseline, verdict: { ...baseline.verdict, ...fields } }),
      /accepted authored/
    );
  }
  assert.throws(() => compare(baseline, publication([move("api", [0])], {})), /different input graphs/);
  const other = publication([move("api", [0])], { [vendor]: "" });
  assert.throws(
    () => compare(baseline, { ...other, verdict: { ...other.verdict, frameMap: undefined } }),
    /original input directory/
  );
  other.verdict.frameMap.sources[entry] = "0".repeat(64);
  assert.throws(() => compare(baseline, other), /different input: entry.mjs/);
  assert.throws(
    () => compare(baseline, publication([move("api", [0])], { [vendor]: "// changed" })),
    /different input: vendor.mjs/
  );
  assert.throws(() => compare(baseline, publication([move("api", [0]), move("extra", [0])], {})), /duplicate unit/);
  assert.throws(
    () => compare(baseline, publication([move("api", [0])], { [entry]: 'import "./missing.mjs";' })),
    /missing static dependency/
  );
  assert.throws(
    () => compare(baseline, publication([move("api", [0])], { "main/api.mjs": 'import "../../entry.mjs";' })),
    /missing static dependency/
  );
  writeFileSync(path.join(other.out, "main/api.mjs"), "// modified");
  assert.throws(() => compare(baseline, other), /stale or missing output/);
});
