import assert from "node:assert/strict";
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const source = path.join(import.meta.dirname, "fixtures/resolved/source/main.js");
const config = path.join(import.meta.dirname, "fixtures/resolved/config.yaml");
const modules = path.join(import.meta.dirname, "fixtures/resolved/modules");
const tmp = process.env.TEST_TMPDIR;

function run(name, { entry = source, flags = ["--placement-only"], selectorFlags = [] } = {}) {
  const out = path.join(tmp, name);
  const result = spawnSync(
    process.env.OPERATIONS,
    [
      ...flags,
      "--spec-config",
      config,
      "--modules-root",
      modules,
      "--chunk",
      "main=main.js",
      ...selectorFlags,
      entry,
      out,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { out, status: result.status, verdict: JSON.parse(result.stdout) };
}

function tree(dir, prefix = "") {
  const files = {};
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const relative = path.join(prefix, entry.name);
    const file = path.join(dir, entry.name);
    if (entry.isDirectory()) Object.assign(files, tree(file, relative));
    else files[relative] = readFileSync(file, "utf8");
  }
  return files;
}

async function load(dir, file) {
  writeFileSync(path.join(dir, "package.json"), '{"type":"module"}\n');
  return import(pathToFileURL(path.join(dir, file)));
}

test("authored selectors resolve in Lean and preserve the input module's behavior", async () => {
  const { out, status, verdict } = run("authored");
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(
    verdict.moves.map(({ owner, target, units, importOrder }) => ({ owner, target, units, importOrder })),
    [
      { owner: "geometry/size", target: "main/geometry/size.mjs", units: [0, 1], importOrder: [] },
      {
        owner: "geometry/area",
        target: "main/geometry/area.mjs",
        units: [2],
        importOrder: ["main/geometry/size.mjs"],
      },
      {
        owner: "text/describe",
        target: "main/text/describe.mjs",
        units: [4, 5],
        importOrder: ["main/geometry/area.mjs"],
      },
    ]
  );

  const original = path.join(tmp, "original");
  mkdirSync(original);
  copyFileSync(source, path.join(original, "main.js"));
  const before = await load(original, "main.js");
  const after = await load(out, "main.js");
  assert.deepEqual(Object.keys(after).sort(), Object.keys(before).sort());
  assert.equal(after.describe(), before.describe());
  assert.equal(after.width, before.width);
});

test("authored keep-going publishes accepted moves and reports a refused rename", () => {
  const { out, status, verdict } = run("keep-going", { flags: ["--placement-only", "--keep-going"] });
  assert.equal(status, 2, JSON.stringify(verdict));
  assert.equal(verdict.status, "partial");
  assert.deepEqual(
    verdict.moves.map(({ owner }) => owner),
    ["geometry/size", "geometry/area", "text/describe"]
  );
  assert.ok(verdict.renames.length > 0);
  assert.ok(verdict.refused.some(({ category }) => category === "collision"));
  assert.ok(existsSync(path.join(out, "main/geometry/size.mjs")));
});

test("a string read implies Window presence, but an undefined read does not", () => {
  const deployment = path.join(tmp, "presence.json");
  const entry = path.join(tmp, "main.js");
  const declarations = readFileSync(source, "utf8").replace('console.log("start");', "");
  const check = (name, mode, startup, expected) => {
    const features = { windowPresence: { mode } };
    writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", features, startup }));
    writeFileSync(entry, declarations + `if (("mode" in self) !== ${mode} || window.mode !== ${expected}) throw 1;`);
    return run(name, { entry, flags: ["--lower-all", "--deployment", deployment] });
  };
  const string = { windowStrings: { mode: "demo" } };
  const undef = { windowUndefined: ["mode"] };
  for (const { status, verdict } of [
    check("present-string", true, string, '"demo"'),
    check("absent-undefined", false, undef, "undefined"),
    check("present-undefined", true, undef, "undefined"),
  ]) {
    assert.equal(status, 0, JSON.stringify(verdict));
  }
  const { status, verdict, out } = check("absent-string", false, string, '"demo"');
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.match(verdict.reason, /startup\.windowStrings: mode is absent from Window/);
  assert.equal(verdict.reference, undefined);
  assert.equal(existsSync(out), false);
});

test("a Window startup property cannot be both a string and undefined", () => {
  const deployment = path.join(tmp, "deployment.json");
  const entry = path.join(tmp, "main.js");
  const declarations = readFileSync(source, "utf8").replace('console.log("start");', "");
  const check = (name, startup, expected) => {
    writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup }));
    writeFileSync(entry, declarations + `if (window.mode !== ${expected}) throw 1;`);
    return run(name, { entry, flags: ["--lower-all", "--deployment", deployment] });
  };
  const windowStrings = { mode: "demo" };
  const windowUndefined = ["mode"];
  for (const { status, verdict } of [
    check("string", { windowStrings, windowUndefined: ["other"] }, '"demo"'),
    check("undefined", { windowUndefined }, "undefined"),
  ]) {
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.reference.end, "normal");
  }
  const { status, verdict, out } = check("conflict", { windowStrings, windowUndefined }, "undefined");
  assert.equal(status, 1);
  assert.match(verdict.reason, /startup\.windowUndefined: mode also has a value in startup\.windowStrings/);
  assert.equal(verdict.reference, undefined);
  assert.equal(existsSync(out), false);
});

test("Window profile and feature values cannot silently mask startup data", () => {
  const deployment = path.join(tmp, "masked.json");
  const entry = path.join(tmp, "main.js");
  writeFileSync(entry, readFileSync(source, "utf8").replace('console.log("start");', ""));
  const check = (name, startup) => {
    const features = { outsideEvent: true };
    writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", features, startup }));
    return run(name, { entry, flags: ["--lower-all", "--deployment", deployment] });
  };
  for (const [result, reason] of [
    [check("identity", { windowUndefined: ["document"] }), /startup\.windowUndefined: document conflicts/],
    [check("masked", { windowStrings: { event: "click" } }), /startup\.windowStrings: event conflicts/],
  ]) {
    assert.equal(result.status, 1);
    assert.match(result.verdict.reason, reason);
    assert.equal(existsSync(result.out), false);
  }
  const consistent = check("same", { windowUndefined: ["event"] });
  assert.equal(consistent.status, 0, JSON.stringify(consistent.verdict));
});

test("typeof-only startup evidence cannot override a known global binding", () => {
  const deployment = path.join(tmp, "binding.json");
  const entry = path.join(tmp, "main.js");
  writeFileSync(entry, readFileSync(source, "utf8").replace('console.log("start");', ""));
  const check = (name) => {
    const startup = { undefinedGlobals: [name] };
    writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup }));
    return run(name, { entry, flags: ["--lower-all", "--deployment", deployment] });
  };
  const { status, verdict, out } = check("document");
  assert.equal(status, 1);
  assert.match(verdict.reason, /startup\.undefinedGlobals: document has a non-undefined startup binding/);
  assert.equal(existsSync(out), false);
  const unanswered = check("optionalShim");
  assert.equal(unanswered.status, 0, JSON.stringify(unanswered.verdict));
});

test("a model stop blocks certified publication after a rename collision", () => {
  const entry = path.join(tmp, "main.js");
  // Keep the moved declarations in order and stop in the retained entry.
  const declarations = readFileSync(source, "utf8").replace('console.log("start");', "");
  writeFileSync(entry, declarations + "\nconst items = [1]; items.length = 0;");
  const { out, status, verdict } = run("stopped", { entry, flags: ["--keep-going"] });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.ok(verdict.renames.length > 0);
  assert.ok(verdict.refused.some(({ category }) => category === "collision"));
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.cause, "model");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("sequential authored steps publish the same modules as one batch", () => {
  const batch = run("batch");
  const sequential = run("sequential", { selectorFlags: ["--sequential"] });
  assert.equal(batch.status, 0, JSON.stringify(batch.verdict));
  assert.equal(sequential.status, 0, JSON.stringify(sequential.verdict));
  assert.deepEqual(tree(sequential.out), tree(batch.out));
});

test("a move that needs an excluded authored owner is refused", () => {
  const { out, status, verdict } = run("excluded", { selectorFlags: ["--exclude", "main::geometry/area"] });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.refusal.primaryCause, "excluded-dependency");
  assert.deepEqual(
    verdict.refusal.missingDependencies.map(({ owner, readerOwner, status }) => [owner, readerOwner, status]),
    [["geometry/area", "text/describe", "excluded"]]
  );
  assert.equal(existsSync(out), false);
});

test("authored chunk imports preserve provider order and refuse missing or reordered providers", async () => {
  const dir = path.join(tmp, "chunk-imports");
  mkdirSync(path.join(dir, "lib"), { recursive: true });
  copyFileSync(source, path.join(dir, "lib/input.js"));
  writeFileSync(path.join(dir, "before.js"), 'console.log("before");\n');
  const entry = path.join(dir, "main.js");
  writeFileSync(entry, 'import "./before.js";\nimport { describe } from "./lib/input.js";\nexport { describe };\n');
  const specModules = path.join(import.meta.dirname, "fixtures/resolved/modules");
  const before = { chunk: "before" };
  const providerOwner = { chunk: "provider", module: "text/describe" };
  const provider = { chunk: "provider" };

  function runChunk(name, imports) {
    const spec = path.join(dir, `${name}.yaml`);
    writeFileSync(
      spec,
      `main_chunk_id: main\nmodule_roots: {main: provider}\ninputs: {root: ., js_list_path: js-files.txt}\nunassigned_mode:\n  main: {kind: inline_in_entry}\n  provider: {kind: inline_in_entry}\nimport_order:\n  main: []\n  provider: [geometry/size, geometry/area, text/describe]\nchunk_imports:\n  main: ${JSON.stringify(imports)}\n`
    );
    const out = path.join(dir, name);
    const result = spawnSync(
      process.env.OPERATIONS,
      [
        "--placement-only",
        "--spec-config",
        spec,
        "--modules-root",
        specModules,
        "--chunk",
        "main=main.js",
        "--chunk",
        "before=before.js",
        "--chunk",
        "provider=lib/input.js",
        entry,
        out,
      ],
      { encoding: "utf8" }
    );
    assert.ifError(result.error);
    assert.equal(result.signal, null, result.stderr);
    return { out, status: result.status, verdict: JSON.parse(result.stdout) };
  }

  const accepted = runChunk("ordered", [before, providerOwner, provider]);
  assert.equal(accepted.status, 0, JSON.stringify(accepted.verdict));
  const emitted = readFileSync(path.join(accepted.out, "main.js"), "utf8");
  assert.deepEqual(
    [...emitted.matchAll(/^import .*?["'](.+?)["']/gm)].map((match) => match[1]),
    ["./before.js", "./lib/provider/text/describe.mjs", "./lib/input.js"]
  );
  assert.equal((await load(accepted.out, "main.js")).describe(), "area: 42");

  const missing = runChunk("missing-provider", [before, providerOwner]);
  assert.equal(missing.status, 1, JSON.stringify(missing.verdict));
  assert.equal(missing.verdict.status, "rejected");
  assert.equal(existsSync(missing.out), false);

  const swapped = runChunk("reordered-providers", [providerOwner, provider, before]);
  assert.equal(swapped.status, 1, JSON.stringify(swapped.verdict));
  assert.equal(swapped.verdict.status, "rejected");
  assert.equal(existsSync(swapped.out), false);
});

test("source-order placement co-locates a writer and renames members in their physical fragments", async () => {
  const dir = path.join(tmp, "authored-startup-phases");
  const specModules = path.join(dir, "modules");
  mkdirSync(path.join(specModules, "local"), { recursive: true });
  mkdirSync(path.join(specModules, "dependency"));
  const entry = path.join(dir, "main.js");
  writeFileSync(
    entry,
    `import { extra } from "./other.mjs";
var count = 1;
const stride = 2;
const advance = () => { count += stride; };
advance();
const total = count + extra;
export { total as result };\n`
  );
  writeFileSync(path.join(dir, "other.mjs"), "const extra = 4; export { extra };\n");
  writeFileSync(
    path.join(specModules, "local/logic.yaml"),
    `source_matches:
  - match: 'var count = 1;'
    bindings: [{local: count, name: counter}]
  - match: 'const advance = () => { count += stride; };'
    bindings: [{local: advance, name: increment}]
  - match: 'const total = count + extra;'
    bindings: [{local: total, name: finalTotal}]
`
  );
  writeFileSync(
    path.join(specModules, "local/constants.yaml"),
    `source_matches:
  - match: 'const stride = 2;'
    bindings: [{local: stride, name: stepSize}]
`
  );
  writeFileSync(
    path.join(specModules, "dependency/offset.yaml"),
    `source_matches:
  - match: 'const extra = 4;'
    bindings: [extra]
`
  );

  function runSourceOrder(label, extraConfig) {
    const spec = path.join(dir, `${label}.yaml`);
    const out = path.join(dir, label);
    writeFileSync(
      spec,
      `main_chunk_id: main
module_roots: {local: main, dependency: other}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {}
import_order: {main: [logic, constants], other: [offset]}
${extraConfig}
`
    );
    const run = spawnSync(
      process.env.OPERATIONS,
      [
        "--renames=on",
        "--spec-config",
        spec,
        "--modules-root",
        specModules,
        "--chunk",
        "main=main.js",
        "--source-order",
        "main",
        "--chunk",
        "other=other.mjs",
        entry,
        out,
      ],
      { encoding: "utf8" }
    );
    assert.ifError(run.error);
    assert.equal(run.signal, null, run.stderr);
    return { out, status: run.status, verdict: JSON.parse(run.stdout) };
  }

  const refused = runSourceOrder("declared-imports", "chunk_imports: {main: []}");
  assert.equal(refused.status, 1, JSON.stringify(refused.verdict));
  assert.match(refused.verdict.reason, /spec declares exact imports for this chunk/);
  assert.equal(existsSync(refused.out), false);

  const accepted = runSourceOrder("colocated", "");
  assert.equal(accepted.status, 0, JSON.stringify(accepted.verdict));
  assert.equal(accepted.verdict.guarantee, "all-outcomes");
  assert.deepEqual(accepted.verdict.startupPlans[0].bindingGroups, [
    { binding: "count", interval: { first: 1, last: 3 } },
  ]);
  assert.deepEqual(
    accepted.verdict.moves.map(({ owner, units, fragments }) => ({ owner, units, fragments })),
    [
      {
        owner: "logic",
        units: [1, 3, 5],
        fragments: [
          { target: "main/__startup/phase_1.mjs", units: [1, 3] },
          { target: "main/logic.mjs", units: [5] },
        ],
      },
      { owner: "constants", units: [2], fragments: [{ target: "main/__startup/phase_1.mjs", units: [2] }] },
      { owner: "offset", units: [0], fragments: undefined },
    ]
  );
  assert.deepEqual(
    accepted.verdict.renames.map(({ to, module }) => [to, module]),
    [
      ["counter", "main/__startup/phase_1.mjs"],
      ["increment", "main/__startup/phase_1.mjs"],
      ["finalTotal", "main/logic.mjs"],
      ["stepSize", "main/__startup/phase_1.mjs"],
    ]
  );
  const emitted = await load(accepted.out, "main.js");
  assert.deepEqual(Object.keys(emitted), ["result"]);
  assert.equal(emitted.result, 7);
});

test("source-order placement keeps transitive private readers at the original module URL", async () => {
  const dir = path.join(tmp, "authored-retained-interval");
  const specModules = path.join(dir, "modules");
  mkdirSync(path.join(specModules, "dependency"), { recursive: true });
  const entry = path.join(dir, "main.mjs");
  writeFileSync(entry, 'import { readUrl as here, total } from "./source.mjs"; export { here, total };');
  writeFileSync(
    path.join(dir, "source.mjs"),
    `const first = 2;
const here = () => import.meta.url;
const location = () => here();
const readUrl = function () { return location(); };
const total = first * 2 + 3;
export { readUrl, total };
`
  );
  writeFileSync(
    path.join(specModules, "dependency/logic.yaml"),
    `source_matches:
  - match: 'const first = 2;'
    bindings: [{local: first, name: initialValue}]
  - match: 'const here = () => import.meta.url;'
    bindings: [{local: here, name: retainedUrl}]
  - match: 'const total = first * 2 + 3;'
    bindings: [{local: total, name: finalValue}]
`
  );
  writeFileSync(
    path.join(specModules, "dependency/retained.yaml"),
    `source_matches:
  - match: 'const readUrl = function () { return location(); };'
    bindings: [{local: readUrl, name: retainedReader}]
`
  );
  const spec = path.join(dir, "config.yaml");
  writeFileSync(
    spec,
    `main_chunk_id: main
module_roots: {dependency: source}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {}
import_order: {source: [logic, retained]}

`
  );
  const out = path.join(dir, "out");
  const run = spawnSync(
    process.env.OPERATIONS,
    [
      "--renames=on",
      "--spec-config",
      spec,
      "--modules-root",
      specModules,
      "--chunk",
      "main=main.mjs",
      "--chunk",
      "source=source.mjs",
      "--source-order",
      "source",
      entry,
      out,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.signal, null, run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(run.status, 0, JSON.stringify(verdict));
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  const [plan] = verdict.startupPlans;
  assert.deepEqual(plan.originalPathUnits, [1]);
  assert.deepEqual(plan.retained, { first: 1, last: 3 });
  assert.deepEqual(plan.retainedReaders, [
    { declaration: 1, reader: 2, bindings: ["here"] },
    { declaration: 2, reader: 3, bindings: ["location"] },
  ]);
  assert.deepEqual(
    verdict.moves.map(({ owner, units, fragments }) => ({ owner, units, fragments })),
    [
      {
        owner: "logic",
        units: [0, 4],
        fragments: [
          { target: "source/logic.mjs", units: [0] },
          { target: "source/__startup/phase_4.mjs", units: [4] },
        ],
      },
    ]
  );
  assert.deepEqual(
    verdict.renames.map(({ to, module }) => [to, module]),
    [
      ["initialValue", "source/logic.mjs"],
      ["finalValue", "source/__startup/phase_4.mjs"],
    ]
  );
  for (const root of [dir, out]) {
    const emitted = await load(root, "main.mjs");
    assert.deepEqual(Object.keys(emitted), ["here", "total"]);
    assert.equal(emitted.here(), pathToFileURL(path.join(root, "source.mjs")).href);
    assert.equal(emitted.total, 7);
  }
});
