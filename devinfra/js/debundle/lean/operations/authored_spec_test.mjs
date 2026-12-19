import assert from "node:assert/strict";
import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const source = path.join(import.meta.dirname, "fixtures/resolved/source/main.js");
const config = path.join(import.meta.dirname, "fixtures/resolved/config.yaml");
const modules = path.join(import.meta.dirname, "fixtures/resolved/modules");
const tmp = process.env.TEST_TMPDIR;

function run(name, { entry = source, spec = config, owners = modules, flags = [], selectorFlags = [] } = {}) {
  const out = path.join(tmp, name);
  const result = spawnSync(
    process.env.OPERATIONS,
    [
      ...flags,
      "--spec-config",
      spec,
      "--modules-root",
      owners,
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

// Deployment checks and the model-stop control keep all moved declarations in order.
const fixture = readFileSync(source, "utf8");
const declarations = fixture.replace('record("start");', "");

function certified({ status, verdict }, expected = 0) {
  assert.equal(status, expected, JSON.stringify(verdict));
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
}

// Moving text/describe hoists label past record("start"). Even a normal
// reference run cannot upgrade this exchange from up-to-stop.
function refusedExchange({ status, verdict, out }) {
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /startup requires all-outcomes/);
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.match(verdict.allOutcomesFailure.reason, /cannot exchange/);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
}

function observe(entry) {
  const probe = `
    const api = await import(process.argv[1]);
    console.log(JSON.stringify({ keys: Object.keys(api), description: api.describe(), width: api.width, events: api.events }));
  `;
  const result = spawnSync(process.execPath, ["--input-type=module", "-e", probe, pathToFileURL(entry).href], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout);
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

function moduleImports(names) {
  return JSON.stringify(names.map((module) => ({ module })));
}

test("named owners preserve startup order across a two-statement interval", async () => {
  const root = path.join(tmp, "intervals");
  const entry = path.join(root, "main.js");
  const owners = path.join(root, "modules");
  const spec = path.join(root, "config.yaml");
  mkdirSync(path.join(owners, "main"), { recursive: true });
  const config = `main_chunk_id: main
module_roots: {main: main}
inputs: {root: ., js_list_path: js-files.txt}
`;
  writeFileSync(
    spec,
    config +
      `unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [start, left, middle, right, finish]}
chunk_imports: {main: [{module: start}, {module: left}, {module: middle}, {module: right}, {module: finish}]}
`
  );
  function pin(owner, names, imports) {
    writeFileSync(
      path.join(owners, "main", owner + ".yaml"),
      `imports: ${moduleImports(imports)}
members: ${JSON.stringify(names.map((name) => ({ selector: { binding: { name, kind: "variable_declarator" } } })))}
`
    );
  }
  pin("start", ["a"], []);
  pin("left", ["left"], ["start"]);
  pin("middle", ["b", "c"], ["left"]);
  pin("right", ["right"], ["middle"]);
  pin("finish", ["result"], ["right"]);
  writeFileSync(
    entry,
    "const a = 1; const left = a + 1; const b = left + 1; const c = b + 1; const right = c + 1; export const result = right + 1;"
  );
  const split = (name) => run(name, { entry, owners, spec });
  const good = split("split-runs");
  certified(good);
  assert.deepEqual(Object.fromEntries(good.verdict.moves.map(({ owner, units }) => [owner, units])), {
    start: [0],
    left: [1],
    middle: [2, 3],
    right: [4],
    finish: [5],
  });
  assert.equal((await load(good.out, "main.js")).result, 6);

  pin("middle", ["b", "c"], []);
  const missing = split("missing-left");
  assert.equal(missing.status, 1);
  assert.match(missing.verdict.reason, /middle\.mjs: imports: missing main\/left\.mjs/);
  assert.equal(existsSync(missing.out), false);
});

test("interval requests reject explicit lists and interleaved owners", () => {
  const root = path.join(tmp, "interleaved-intervals");
  const entry = path.join(root, "main.js");
  const owners = path.join(root, "modules");
  const spec = path.join(root, "config.yaml");
  mkdirSync(path.join(owners, "main"), { recursive: true });
  const split = (name) => run(name, { entry, owners, spec });
  const config = `main_chunk_id: main
module_roots: {main: main}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: catchall_file, target: rest, split_intervals: true}}
import_order: {main: [rest, left, right]}
`;
  for (const name of ["left", "right"]) {
    writeFileSync(
      path.join(owners, "main", name + ".yaml"),
      `members: [{selector: {binding: {name: ${name}, kind: variable_declarator}}}]`
    );
  }
  writeFileSync(entry, "const a = 7; const left = 7; const right = 7; export const end = 7;");
  writeFileSync(spec, config + "chunk_imports: {main: []}\n");
  const explicit = split("explicit-interval-imports");
  assert.equal(explicit.status, 1);
  assert.match(explicit.verdict.reason, /requires inferred imports/);
  assert.equal(existsSync(explicit.out), false);

  // The two equal literals in left cannot straddle right in one physical module.
  writeFileSync(spec, config);
  writeFileSync(
    path.join(owners, "main/left.yaml"),
    `members:
  - selector: {binding: {name: left, kind: variable_declarator}}
  - selector: {binding: {name: end, kind: variable_declarator}}
`
  );
  const interleaved = split("interleaved-named-owner");
  // When the assignments cannot exchange, keep that primary refusal too.
  writeFileSync(entry, "const a = {}; const left = a.x = 1; const right = a.x = 2; export const end = a.x = 3;");
  const conflicting = split("interleaved-writes");
  assert.match(interleaved.verdict.reason, /could not preserve exact startup order/);
  assert.match(conflicting.verdict.reason, /cannot exchange units/);
  for (const attempt of [interleaved, conflicting]) {
    assert.equal(attempt.status, 1);
    assert.ok(
      attempt.verdict.reason.includes(
        "main.js unit 1 (linked 1) in main/left.mjs → main.js unit 2 (linked 2) in main/right.mjs → " +
          "main.js unit 3 (linked 3) in main/left.mjs"
      ),
      attempt.verdict.reason
    );
    assert.equal(existsSync(attempt.out), false);
  }
});

test("explicit helper and public owners retain their own annotations", async () => {
  const root = path.join(tmp, "private-helper-runs");
  const entry = path.join(root, "main.js");
  const owners = path.join(root, "modules");
  const spec = path.join(root, "config.yaml");
  mkdirSync(path.join(owners, "main"), { recursive: true });
  writeFileSync(
    entry,
    "function helper(x){return x+1} export const middle=40; export function quantile(){return helper(middle)}"
  );
  writeFileSync(
    spec,
    `main_chunk_id: main
module_roots: {main: main}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [helper, middle, quantile]}
chunk_imports: {main: [{module: helper}, {module: middle}, {module: quantile}]}
`
  );
  const helperSpec = path.join(owners, "main/helper.yaml");
  const annotated = `imports: []
members: [{selector: {binding: {name: helper}}}]
annotations:
  helper: {comment: Increment input}
`;
  writeFileSync(helperSpec, annotated);
  writeFileSync(path.join(owners, "main/middle.yaml"), "imports: []\nmembers: [{selector: {export: middle}}]");
  const quantileSpec = path.join(owners, "main/quantile.yaml");
  const config = `imports: [{module: helper}, {module: middle}]
members: [{selector: {export: quantile}}]
comment: Quantile module
annotations:
  quantile: {comment: Public entry}
`;
  writeFileSync(quantileSpec, config);
  const split = (name) => run(name, { entry, owners, spec });
  const good = split("private-helper-runs-good");
  certified(good);
  assert.deepEqual(Object.fromEntries(good.verdict.moves.map(({ owner, units }) => [owner, units])), {
    helper: [0],
    middle: [1],
    quantile: [2],
  });
  assert.equal((await load(good.out, "main.js")).quantile(), 41);

  const helper = readFileSync(path.join(good.out, "main/helper.mjs"), "utf8");
  const canonical = readFileSync(path.join(good.out, "main/quantile.mjs"), "utf8");
  assert.match(helper, /\/\/ Increment input\nfunction helper\(/);
  assert.doesNotMatch(helper, /Quantile module|Public entry/);
  assert.match(canonical, /^\/\/ Quantile module\n/);
  assert.match(canonical, /\/\/ Public entry\nfunction quantile\(/);
  assert.doesNotMatch(canonical, /Increment input/);

  writeFileSync(helperSpec, annotated.replace("helper:", "stale:"));
  const stale = split("stale-helper-annotation");
  assert.equal(stale.status, 1);
  assert.match(stale.verdict.reason, /annotation stale names 0 members/);
  assert.equal(existsSync(stale.out), false);

  writeFileSync(helperSpec, annotated);
  // A second explicit claim cannot take the helper away from its owner.
  writeFileSync(
    quantileSpec,
    config + '\nsource_matches: [{match: "function pinned(x){return x+1}", bindings: [pinned]}]'
  );
  const refused = split("explicit-helper-part");
  assert.equal(refused.status, 1);
  assert.match(refused.verdict.reason, /duplicate_claim/);
  assert.equal(existsSync(refused.out), false);

  writeFileSync(quantileSpec, config + '\nsource_matches: [{match: "const absent = 81;", bindings: [absent]}]');
  const missing = split("missing-slice-claim");
  assert.equal(missing.status, 1);
  assert.deepEqual(missing.verdict.selectorFailure.counts, { no_match: 1 });
  assert.equal(existsSync(missing.out), false);
});

function registrationCycle(label, order) {
  const root = path.join(tmp, label);
  const entry = path.join(root, "main.js");
  const owners = path.join(root, "modules");
  const spec = path.join(root, "config.yaml");
  mkdirSync(path.join(owners, "main"), { recursive: true });
  function split(name, ...imports) {
    writeFileSync(
      spec,
      `main_chunk_id: main
module_roots: {main: main}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: catchall_file, target: body}}
import_order: {main: [${order.join(", ")}]}
chunk_imports:
  main: ${moduleImports(imports)}
`
    );
    return run(name, { entry, spec, owners, flags: ["--host-promise", "ecmascript"] });
  }
  return { root, entry, owners, split };
}

test("enter the catchall first so registration captures its later live binding", async () => {
  const { root, entry, owners, split } = registrationCycle("lazy-facade", ["reg", "mid", "body"]);
  writeFileSync(
    entry,
    `const register = get => get;
     export const read = register(() => late);
     const tag = typeof Error;
     const make = message => new Error(message);
     let late = tag === "function" ? make : null;
     export const ready = read() === make;
     export function replace(next) { late = next; }`
  );
  writeFileSync(
    path.join(owners, "main/reg.yaml"),
    `imports: [{module: body}]
members:
  - selector: {binding: {name: register, kind: variable_declarator}}
  - selector: {binding: {name: read, kind: variable_declarator}}
`
  );
  writeFileSync(
    path.join(owners, "main/mid.yaml"),
    `imports: []
members:
  - selector: {binding: {name: tag, kind: variable_declarator}}
  - selector: {binding: {name: make, kind: variable_declarator}}
`
  );
  writeFileSync(path.join(owners, "main/body.yaml"), "imports: [{module: reg}, {module: mid}]\n");
  const good = split("body-first", "body", "reg", "mid");
  certified(good);
  for (const dir of [root, good.out]) {
    const api = await load(dir, "main.js");
    assert.deepEqual(Object.keys(api), ["read", "ready", "replace"]);
    assert.equal(api.ready, true);
    assert.equal(api.read()("ok").message, "ok");
    api.replace(42);
    assert.equal(api.read(), 42);
  }

  // Entering through reg would call read in body before registration runs.
  const bad = split("reg-first", "reg", "body", "mid");
  assert.equal(bad.status, 1, JSON.stringify(bad.verdict));
  assert.match(bad.verdict.reason, /cannot exchange units 1 and 2/);
  assert.equal(existsSync(bad.out), false);
});

test("a side-effect import orders two registrations before their getters run", async () => {
  const { root, entry, owners, split } = registrationCycle("two-getters", ["helper", "root", "external", "body"]);
  writeFileSync(
    entry,
    `const install = (target, get) => Object.defineProperty(target, "v", {get, enumerable: true});
     export const root = {};
     install(root, () => late + external.v);
     export const external = {};
     install(external, () => other);
     let late = 1;
     let other = 2;
     export const ready = root.v + external.v;
     export function replace(x) { late = x; other = x + 1; }`
  );
  const owner = (name, text) => writeFileSync(path.join(owners, "main", name + ".yaml"), text);
  owner("helper", "imports: []\nmembers: [{selector: {binding: {name: install}}}]\n");
  owner(
    "root",
    `imports: [{module: helper}, {module: external}, {module: body}]
members: [{selector: {binding: {name: root}}}]
source_matches:
  - match: 'install(root, () => late + external.v);'
    claim_statement: true
`
  );
  function attempt(name, bodyImports, externalImports) {
    owner("body", `imports: ${moduleImports(bodyImports)}\n`);
    owner(
      "external",
      `imports: ${moduleImports(externalImports)}
members: [{selector: {binding: {name: external}}}]
source_matches:
  - match: 'install(external, () => other);'
    claim_statement: true
`
    );
    return split(name, "body", "helper", "root", "external");
  }
  const good = attempt("ordered-getters", ["external", "root"], ["helper", "root", "body"]);
  certified(good);
  assert.match(readFileSync(path.join(good.out, "main/external.mjs"), "utf8"), /import ["']\.\/root\.mjs["']/);
  for (const dir of [root, good.out]) {
    const api = await load(dir, "main.js");
    assert.deepEqual([api.ready, api.root.v, api.external.v], [5, 3, 2]);
    api.replace(20);
    assert.deepEqual([api.root.v, api.external.v], [41, 21]);
  }
  for (const bad of [
    attempt("missing-edge", ["external", "root"], ["helper", "body"]),
    attempt("reversed-visits", ["root", "external"], ["helper", "root", "body"]),
  ]) {
    assert.equal(bad.status, 1, JSON.stringify(bad.verdict));
    assert.match(bad.verdict.reason, /cannot exchange units 2 and 3; unit 4 may throw/);
    assert.equal(existsSync(bad.out), false);
  }
});

test("an import priority cannot silently lose a selector before resolution", async () => {
  const root = path.join(tmp, "requested-pair");
  const entry = path.join(root, "entry.mjs");
  const spec = path.join(root, "config.yaml");
  mkdirSync(root);
  writeFileSync(entry, "const a = 5; const b = 9; export const result = a + b;");
  writeFileSync(path.join(root, "js-files.txt"), "entry.mjs\n");
  writeFileSync(
    spec,
    `main_chunk_id: main
module_roots: {input: main}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [left, right]}
chunk_imports: {main: [{module: left}, {module: right}]}
`
  );
  for (const name of ["missing", "right.yml", "wrong.yaml", "right.yaml"]) {
    const dir = path.join(root, name);
    const out = path.join(dir, "out");
    mkdirSync(path.join(dir, "input"), { recursive: true });
    writeFileSync(
      path.join(dir, "input/left.yaml"),
      "imports: []\nsource_matches:\n  - match: 'const first = 5;'\n    bindings: [first]\n"
    );
    if (name !== "missing") {
      writeFileSync(
        path.join(dir, "input", name),
        "imports: []\nmembers:\n  - name: second\n    selector: {binding: {name: b, kind: variable_declarator}}\n"
      );
    }
    const args = [
      "--renames=on",
      "--spec-config",
      spec,
      "--modules-root",
      dir,
      "--chunk",
      "main=entry.mjs",
      entry,
      out,
    ];
    const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
    assert.ifError(result.error);
    const verdict = JSON.parse(result.stdout);
    if (name !== "right.yaml") {
      assert.equal(result.status, 1, result.stdout);
      assert.match(verdict.reason, /main::right.*selector module/);
      if (name === "right.yml") assert.match(verdict.reason, /right\.yml.*\.yaml/);
      assert.equal(verdict.certificateStartup, undefined);
      assert.equal(existsSync(out), false);
      continue;
    }
    assert.equal(result.status, 0, result.stdout);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal((await load(out, "main/left.mjs")).first, 5);
    assert.equal((await load(out, "main/right.mjs")).second, 9);
    assert.equal((await load(out, "entry.mjs")).result, 14);
  }
});

test("both graph routes certify a literal exchange beside a live tagged template", async () => {
  const root = path.join(tmp, "template-exchange");
  const owners = path.join(root, "modules");
  mkdirSync(path.join(owners, "main"), { recursive: true });
  const entry = path.join(root, "main.js");
  writeFileSync(
    entry,
    "const left = 40; const right = 2; function tag(s) { return s[0]; } export const label = tag`ok`; export const answer = left + right;"
  );
  const spec = path.join(root, "config.yaml");
  writeFileSync(
    spec,
    `main_chunk_id: main
module_roots: {main: main}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [right]}
chunk_imports: {main: [{module: right}]}
`
  );
  writeFileSync(path.join(root, "js-files.txt"), "main.js\n");
  writeFileSync(
    path.join(owners, "main/right.yaml"),
    "imports: []\nmembers:\n  - name: right\n    selector: {binding: {name: right, kind: variable_declarator}}\n"
  );
  const log = path.join(root, "request.json");
  writeFileSync(
    log,
    JSON.stringify([
      { source: "main.js", target: "right.mjs", units: [1], importOrder: [], imports: { "main.js": ["right.mjs"] } },
    ])
  );
  const original = await load(root, "main.js");
  assert.deepEqual({ ...original }, { label: "ok", answer: 42 });
  for (const [name, args, target] of [
    ["request", [entry, log], "right.mjs"],
    ["authored", ["--spec-config", spec, "--modules-root", owners, "--chunk", "main=main.js", entry], "main/right.mjs"],
  ]) {
    const out = path.join(root, name);
    const result = spawnSync(process.env.OPERATIONS, [...args, out], { encoding: "utf8" });
    assert.ifError(result.error);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(verdict.modules.toSorted(), ["main.js", target]);
    assert.deepEqual({ ...(await load(out, "main.js")) }, { ...original });
  }
});

test("the full authored layout is a preview in both batch and sequential order", () => {
  const batch = run("authored");
  refusedExchange(batch);
  const { namedUnits } = batch.verdict.allOutcomesFailure;
  assert.deepEqual(
    namedUnits.map(({ source }) => fixture.slice(...source.range)),
    ['record("start");', 'label = "area"']
  );
  refusedExchange(run("authored-sequential", { selectorFlags: ["--sequential"] }));
  const flags = ["--placement-only"];
  const { out, status, verdict } = run("authored-preview", { flags });
  const sequential = run("sequential-preview", { flags, selectorFlags: ["--sequential"] });
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(sequential.status, 0, JSON.stringify(sequential.verdict));
  for (const preview of [verdict, sequential.verdict]) {
    assert.equal(preview.mode, "placement-only");
    assert.equal(preview.certificateStartup, undefined);
  }
  assert.deepEqual(tree(sequential.out), tree(out));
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

  assert.deepEqual(observe(path.join(out, "main.js")), observe(source));
});

test("an atomic rename collision reports the refusal without claiming the planned edits", () => {
  const { out, status, verdict } = run("atomic-collision", { flags: ["--renames=on"] });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.mode, "certified-startup");
  assert.match(verdict.reason, /label/);
  assert.ok(verdict.refusal.operation > verdict.moves.length);
  assert.equal(existsSync(out), false);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(verdict.renames, undefined);
});

test("authored keep-going certifies the accepted edits and reports a refused rename", () => {
  const flags = ["--keep-going"];
  const partial = run("keep-going", { flags, selectorFlags: ["--exclude", "main::text/describe"] });
  certified(partial, 2);
  assert.deepEqual(observe(path.join(partial.out, "main.js")), observe(source));

  const denied = run("keep-full", { flags });
  refusedExchange(denied);
  const preview = run("keep-preview", { flags: [...flags, "--placement-only"] });
  assert.equal(preview.status, 2, JSON.stringify(preview.verdict));
  assert.equal(preview.verdict.mode, "placement-only");
  assert.equal(preview.verdict.certificateStartup, undefined);
  for (const { verdict } of [partial, preview]) {
    assert.equal(verdict.status, "partial");
    assert.ok(verdict.renames.length > 0);
    assert.ok(verdict.refused.some(({ category }) => category === "collision"));
  }
  assert.deepEqual(
    preview.verdict.moves.map(({ owner }) => owner),
    ["geometry/size", "geometry/area", "text/describe"]
  );
  assert.ok(existsSync(path.join(preview.out, "main/geometry/size.mjs")));
  assert.deepEqual(observe(path.join(preview.out, "main.js")), observe(source));
});

test("Window preview reports machine coverage for the staged declarations", () => {
  const deployment = path.join(tmp, "ordered-window.json");
  const entry = path.join(tmp, "main.js");
  writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup: {} }));
  writeFileSync(entry, declarations);
  const flags = ["--lower-all", "--deployment", deployment, "--placement-only"];
  const { status, verdict, out } = run("ordered-window-preview", { entry, flags });
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.previewMachineGuarantee, verdict.guarantee);
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(observe(path.join(out, "main.js")), observe(entry));

  writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup: { now: [123] } }));
  const unused = run("ordered-window-unused", { entry, flags });
  assert.equal(unused.status, 1, JSON.stringify(unused.verdict));
  assert.match(unused.verdict.reason, /unused Date\.now deployment inputs/);
  assert.equal(unused.verdict.previewMachineGuarantee, undefined);
  assert.equal(existsSync(unused.out), false);
});

test("Window replay checks a weak preview without certifying it", () => {
  const deployment = path.join(tmp, "weak-window.json");
  const flags = ["--lower-all", "--deployment", deployment];
  writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup: {} }));
  refusedExchange(run("weak-window-strict", { flags }));

  const preview = [...flags, "--placement-only"];
  const { status, verdict, out } = run("weak-window-preview", { flags: preview });
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "placement-only");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(observe(path.join(out, "main.js")), observe(source));

  writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup: { now: [123] } }));
  const unused = run("weak-window-unused", { flags: preview });
  assert.equal(unused.status, 1, JSON.stringify(unused.verdict));
  assert.equal(unused.verdict.previewMachineGuarantee, undefined);
  assert.match(unused.verdict.reason, /unused Date\.now deployment inputs/);
  assert.equal(existsSync(unused.out), false);
});

test("a string read implies Window presence, but an undefined read does not", () => {
  const deployment = path.join(tmp, "presence.json");
  const entry = path.join(tmp, "main.js");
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
  writeFileSync(entry, declarations);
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
  writeFileSync(entry, declarations);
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
  writeFileSync(entry, declarations + "\nconst items = [1]; items.length = 0;");
  const { out, status, verdict } = run("stopped", { entry, flags: ["--keep-going"] });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.ok(verdict.renames.length > 0);
  assert.ok(verdict.refused.some(({ category }) => category === "collision"));
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.cause, "model");
  assert.match(verdict.reference.reason, /array length/);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("sequential authored steps publish the same modules as one batch", () => {
  const selectorFlags = ["--exclude", "main::text/describe"];
  const batch = run("batch", { selectorFlags });
  const sequential = run("sequential", { selectorFlags: [...selectorFlags, "--sequential"] });
  const original = observe(source);
  assert.deepEqual(original, {
    keys: ["describe", "events", "width"],
    description: "area: 42",
    width: 6,
    events: "start",
  });
  for (const result of [batch, sequential]) {
    certified(result);
    assert.deepEqual(
      result.verdict.moves.map(({ owner }) => owner),
      ["geometry/size", "geometry/area"]
    );
    assert.deepEqual(observe(path.join(result.out, "main.js")), original);
  }
  assert.deepEqual(tree(sequential.out), tree(batch.out));
});

test("reject repeated selector inputs before reading their paths", () => {
  const missing = path.join(tmp, "missing");
  for (const flag of ["--spec-config", "--modules-root", "--modules-manifest"]) {
    const selectorFlags = flag === "--modules-manifest" ? [flag, missing, flag, missing] : [flag, missing];
    const { out, status, verdict } = run(`duplicate${flag}`, { selectorFlags });
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.reason, `${flag} can be specified only once`);
    assert.equal(existsSync(out), false);
  }
});

test("explicit exclusions may leave no moves after reading every declared selector", async () => {
  const owners = ["geometry/size", "geometry/area", "text/describe"];
  const manifest = path.join(tmp, "selectors.json");
  const entry = path.join(tmp, "main.js");
  writeFileSync(
    entry,
    'const width = 3, height = 4; const area = width * height; const label = "size: "; export function describe() { return label + area; }'
  );
  writeFileSync(manifest, JSON.stringify(owners.map((owner) => path.join(modules, "main", owner + ".yaml"))));
  const { out, status, verdict } = run("all-excluded", {
    entry,
    flags: [],
    selectorFlags: ["--modules-manifest", manifest, ...owners.flatMap((owner) => ["--exclude", "main::" + owner])],
  });
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(Object.keys(tree(out)), ["main.js"]);
  assert.equal((await load(out, "main.js")).describe(), "size: 12");
});

test("a move that needs an excluded authored owner is refused", () => {
  const { out, status, verdict } = run("excluded", { selectorFlags: ["--exclude", "main::geometry/area"] });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.certificateStartup, undefined);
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
  // Both chunks append to the same state without importing each other.
  writeFileSync(
    path.join(dir, "events.js"),
    'let order = ""; export function mark(name) { order += name; return order; }'
  );
  writeFileSync(path.join(dir, "before.js"), 'import { mark } from "./events.js"; mark("before:");');
  const providerSource = fixture.replace('record("start");', 'record(mark("start"));');
  writeFileSync(path.join(dir, "lib/input.js"), 'import { mark } from "../events.js";\n' + providerSource);
  const entry = path.join(dir, "main.js");
  const first = 'import "./before.js";';
  const second = 'import { describe, events } from "./lib/input.js";';
  const expose = "export { describe, events };";
  writeFileSync(entry, [first, second, expose].join("\n"));
  const reversed = path.join(dir, "reversed.js");
  writeFileSync(reversed, [second, first, expose].join("\n"));
  const specModules = path.join(import.meta.dirname, "fixtures/resolved/modules");
  const before = { chunk: "before" };
  const providerOwner = { chunk: "provider", module: "text/describe" };
  const provider = { chunk: "provider" };

  function runChunk(name, imports, { flags = [], selectorFlags = [] } = {}) {
    const spec = path.join(dir, `${name}.yaml`);
    writeFileSync(
      spec,
      `main_chunk_id: main\nmodule_roots: {main: provider}\ninputs: {root: ., js_list_path: js-files.txt}\nunassigned_mode:\n  main: {kind: inline_in_entry}\n  provider: {kind: inline_in_entry}\nimport_order:\n  main: []\n  provider: [geometry/size, geometry/area, text/describe]\nchunk_imports:\n  main: ${JSON.stringify(imports)}\n`
    );
    const out = path.join(dir, name);
    const result = spawnSync(
      process.env.OPERATIONS,
      [
        ...flags,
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

  // The provider records the prefix it saw when it initialized.
  const original = observe(entry);
  assert.deepEqual(original, { keys: ["describe", "events"], description: "area: 42", events: "before:start" });
  assert.deepEqual(observe(reversed), { ...original, events: "start" });
  const area = { chunk: "provider", module: "geometry/area" };
  const strict = runChunk("ordered-area", [before, area, provider], {
    selectorFlags: ["--exclude", "provider::text/describe"],
  });
  certified(strict);
  assert.ok(strict.verdict.moves.some(({ owner, chunk }) => owner === "geometry/area" && chunk === "provider"));
  assert.deepEqual(observe(path.join(strict.out, "main.js")), original);

  const ordered = [before, providerOwner, provider];
  refusedExchange(runChunk("ordered", ordered));
  const accepted = runChunk("ordered-preview", ordered, { flags: ["--placement-only"] });
  assert.equal(accepted.status, 0, JSON.stringify(accepted.verdict));
  assert.equal(accepted.verdict.mode, "placement-only");
  assert.equal(accepted.verdict.certificateStartup, undefined);
  assert.deepEqual(observe(path.join(accepted.out, "main.js")), original);
  const emitted = readFileSync(path.join(accepted.out, "main.js"), "utf8");
  assert.deepEqual(
    [...emitted.matchAll(/^import .*?["'](.+?)["']/gm)].map((match) => match[1]),
    ["./before.js", "./lib/provider/text/describe.mjs", "./lib/input.js"]
  );
  assert.equal((await load(accepted.out, "main.js")).describe(), "area: 42");

  const missing = runChunk("missing-provider", [before, providerOwner]);
  assert.equal(missing.status, 1, JSON.stringify(missing.verdict));
  assert.equal(missing.verdict.status, "rejected");
  assert.match(missing.verdict.reason, /missing lib\/input\.js/);
  assert.equal(missing.verdict.certificateStartup, undefined);
  assert.equal(existsSync(missing.out), false);

  const swapped = runChunk("reordered-providers", [providerOwner, provider, before]);
  assert.equal(swapped.status, 1, JSON.stringify(swapped.verdict));
  assert.equal(swapped.verdict.status, "rejected");
  assert.match(swapped.verdict.reason, /cannot exchange/);
  assert.equal(swapped.verdict.certificateStartup, undefined);
  assert.equal(existsSync(swapped.out), false);
});

test("authored startup reconciles ambient promises with represented Window values", () => {
  const deployment = path.join(tmp, "promises.json");
  const entry = path.join(tmp, "main.js");
  const check = (name, startup, promise, checkValue) => {
    writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", startup }));
    writeFileSync(entry, declarations + checkValue);
    return run(name, { entry, flags: ["--lower-all", "--deployment", deployment, "--host-promise", promise] });
  };
  const string = { windowStrings: { mode: "demo" } };
  const promised = "window-property-undefined:mode";
  const probe = "if (window.mode !== undefined) throw 1;";
  for (const [name, code] of [
    ["read", probe],
    ["unused", ""],
  ]) {
    const { status, verdict, out } = check(name, string, promised, code);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, /window\.mode/);
    assert.equal(verdict.reference, undefined);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
  for (const { status, verdict } of [
    check("matching", { windowUndefined: ["mode"] }, promised, probe),
    check("distinct", string, "window-property-undefined:other", 'if (window.mode !== "demo") throw 1;'),
  ]) {
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal(verdict.certificateStartup.candidateReplayMatched, true);
  }
});

test("a Window expando is a global property that globalThis, window and self share", () => {
  const deployment = path.join(tmp, "window-expando.json");
  const entry = path.join(tmp, "main.js");
  const expandos = [{ owner: "window", key: "_config", kind: "handle" }];
  const write = (extra = {}) =>
    writeFileSync(
      deployment,
      JSON.stringify({ version: 1, profile: "window", ...extra, startup: { expandos, ...extra.startup } })
    );
  write();
  // Create the shared config once, then read it back through the global.
  const writes = `
    if (globalThis._config !== undefined) throw 1;
    var _a;
    (_a = globalThis)._config ?? (_a._config = {});
    const config = globalThis._config;
    config.tag = 1;
    if (window._config !== config || self._config !== config || !("_config" in window)) throw 2;
    (_a = globalThis)._config ?? (_a._config = {});
    if (globalThis._config.tag !== 1) throw 3;
  `;
  const flags = ["--lower-all", "--deployment", deployment];
  writeFileSync(entry, declarations + writes);
  const { status, verdict } = run("window-expando", { entry, flags });
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  // The bare binding is the same property, but the profile does not answer it.
  writeFileSync(entry, declarations + "globalThis._config = {}; if (!_config) throw 4;");
  const binding = run("window-expando-binding", { entry, flags });
  assert.equal(binding.status, 1, JSON.stringify(binding.verdict));
  assert.equal(binding.verdict.certificateStartup, undefined);
  assert.deepEqual(binding.verdict.reference.unansweredHostRef, { kind: "binding", name: "_config" });

  // Fixed observations of the same name would not see a write.
  writeFileSync(entry, declarations + writes);
  for (const [name, extra, promise, reason] of [
    ["presence", { features: { windowPresence: { _config: false } } }, [], /window\._config is also a fixed/],
    ["undefined-global", { startup: { undefinedGlobals: ["_config"] } }, [], /window\._config is also a fixed/],
    ["promise", {}, ["--host-promise", "window-property-undefined:_config"], /window\._config is an expando/],
  ]) {
    write(extra);
    const refused = run(`window-expando-${name}`, { entry, flags: [...flags, ...promise] });
    assert.equal(refused.status, 1, JSON.stringify(refused.verdict));
    assert.match(refused.verdict.reason, reason);
  }
});

test("a written document expando supersedes its initial absence, even after writing undefined", () => {
  const deployment = path.join(tmp, "expando.json");
  const entry = path.join(tmp, "main.js");
  const expandos = [
    { owner: "document", key: "_x", kind: "primitive" },
    { owner: "document", key: "_obj", kind: "handle" },
  ];
  const dom = { documentPresence: { _x: false, _obj: false, _other: false } };
  writeFileSync(deployment, JSON.stringify({ version: 1, profile: "window", dom, startup: { expandos } }));
  const writes = `
    if ("_x" in document || document._x !== undefined) throw 1;
    document._x = 7;
    if (document._x !== 7 || !("_x" in document)) throw 2;
    document._x = undefined;
    if (document._x !== undefined || !("_x" in document)) throw 3;
    const obj = {};
    document._obj = obj;
    if (document._obj !== obj || !("_obj" in document) || "_other" in document) throw 4;
  `;
  const flags = ["--lower-all", "--deployment", deployment];
  writeFileSync(entry, declarations + writes);
  const { status, verdict } = run("expando", { entry, flags });
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(verdict.certificateStartup.candidateReplayMatched, true);

  writeFileSync(entry, declarations + 'document._x = 7; if ("_x" in document) throw 5;');
  const stale = run("stale", { entry, flags });
  assert.equal(stale.status, 1, JSON.stringify(stale.verdict));
  assert.match(stale.verdict.reason, /threw/);
  assert.equal(stale.verdict.certificateStartup, undefined);
  assert.equal(existsSync(stale.out), false);
});

test("reject misnamed YAML selectors even without import_order and load the ordered .yaml split", async () => {
  const root = path.join(tmp, "unordered-extension");
  const entry = path.join(root, "entry.mjs");
  const spec = path.join(root, "config.yaml");
  mkdirSync(root);
  writeFileSync(entry, "const a = 5; export const result = a + 1;");
  writeFileSync(path.join(root, "js-files.txt"), "entry.mjs\n");
  const settings = `main_chunk_id: main
module_roots: {input: main}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
`;
  for (const [index, name] of ["part.yml", "part.YML", "part.Yaml", "part.yaml"].entries()) {
    writeFileSync(
      spec,
      settings + (name === "part.yaml" ? "import_order: {main: [part]}\nchunk_imports: {main: [{module: part}]}\n" : "")
    );
    const dir = path.join(root, String(index));
    const out = path.join(dir, "out");
    mkdirSync(path.join(dir, "input"), { recursive: true });
    writeFileSync(
      path.join(dir, "input", name),
      "imports: []\nsource_matches:\n  - match: 'const first = 5;'\n    bindings: [first]\n"
    );
    const result = spawnSync(
      process.env.OPERATIONS,
      ["--renames=on", "--spec-config", spec, "--modules-root", dir, "--chunk", "main=entry.mjs", entry, out],
      { encoding: "utf8" }
    );
    assert.ifError(result.error);
    const verdict = JSON.parse(result.stdout);
    if (name !== "part.yaml") {
      assert.equal(result.status, 1, result.stdout);
      assert.equal(verdict.status, "rejected");
      assert.ok(verdict.reason.includes(`unsupported selector module ${name}; use .yaml`), verdict.reason);
      assert.equal(verdict.certificateStartup, undefined);
      assert.equal(existsSync(out), false);
      continue;
    }
    certified({ status: result.status, verdict });
    assert.equal((await load(out, "main/part.mjs")).first, 5);
    assert.equal((await load(out, "entry.mjs")).result, 6);
  }
});

test("authored targets cannot capture a deferred resource", async () => {
  const dir = path.join(tmp, "deferred");
  const root = path.join(dir, "modules");
  mkdirSync(root, { recursive: true });
  const spec = path.join(dir, "config.yaml");
  writeFileSync(
    spec,
    `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [piece]}
chunk_imports: {main: [{module: piece}]}
`
  );
  writeFileSync(
    path.join(root, "piece.yaml"),
    "imports: []\nmembers:\n  - selector:\n      binding: {name: value, kind: variable_declarator}\n"
  );
  const entry = path.join(dir, "entry.mjs");
  writeFileSync(path.join(dir, "js-files.txt"), "entry.mjs\n");
  const out = path.join(dir, "out");
  const split = (request) => {
    writeFileSync(entry, `const value = 6; export { value }; export function load() { return import("${request}"); }`);
    const result = spawnSync(
      process.env.OPERATIONS,
      ["--spec-config", spec, "--modules-root", root, "--chunk", "main=entry.mjs", entry, out],
      { encoding: "utf8" }
    );
    assert.ifError(result.error);
    return result;
  };
  const bad = split("./main/%70iece.mjs#v");
  assert.equal(bad.status, 1, bad.stdout + bad.stderr);
  assert.match(JSON.parse(bad.stdout).reason, /main\/piece\.mjs.*requested by import/);
  assert.equal(existsSync(out), false);
  const good = split("./main/neighbor.mjs#v");
  assert.equal(good.status, 0, good.stdout + good.stderr);
  certified({ status: good.status, verdict: JSON.parse(good.stdout) });
  assert.equal((await import(path.join(out, "main/piece.mjs"))).value, 6);
  const emitted = await import(path.join(out, "entry.mjs"));
  assert.equal(emitted.value, 6);
  await assert.rejects(emitted.load(), { code: "ERR_MODULE_NOT_FOUND" });
});

// Entering the provider first used to trigger a second plan through copy.
function refusedEarlyRead({ status, verdict, out }, units, imports) {
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /before its initialization \(TDZ\)/);
  const failure = verdict.refusal.scheduleFailure;
  assert.deepEqual(
    failure.namedUnits.map(({ id }) => id),
    units
  );
  assert.deepEqual(verdict.batchCheck.request.imports, imports);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
}

test("authored owner imports enter a retained dependency through its continuation", async () => {
  const dir = path.join(tmp, "retained-dependency");
  const owners = path.join(dir, "modules");
  mkdirSync(path.join(owners, "input"), { recursive: true });
  const spec = path.join(dir, "config.yaml");
  const entry = path.join(dir, "entry.mjs");
  writeFileSync(entry, 'import { snapshot, here, state } from "./data.mjs"; export { snapshot, here, state };');
  writeFileSync(
    path.join(dir, "data.mjs"),
    `
    export const here = () => import.meta.url;
    export const state = { value: 42 };
    const snapshot = state;
    export { snapshot };
  `
  );
  writeFileSync(path.join(dir, "js-files.txt"), "entry.mjs\ndata.mjs\n");
  const config = `main_chunk_id: main
module_roots: {input: data}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {data: {kind: inline_in_entry}}
import_order: {data: [copy]}
`;
  function attempt(name, imports) {
    writeFileSync(
      path.join(owners, "input/copy.yaml"),
      `members:
  - name: saved
    selector: {binding: {name: snapshot, kind: variable_declarator}}
${imports}`
    );
    const out = path.join(dir, name);
    const args = [
      "--lower-all",
      "--renames=on",
      "--spec-config",
      spec,
      "--modules-root",
      owners,
      "--chunk",
      "main=entry.mjs",
      "--chunk",
      "data=data.mjs",
      entry,
      out,
    ];
    const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
    assert.ifError(result.error);
    return { out, status: result.status, verdict: JSON.parse(result.stdout) };
  }
  writeFileSync(spec, config);
  refusedEarlyRead(attempt("omitted", ""), [3, 4], { "data.mjs": ["data/copy.mjs"] });

  writeFileSync(
    spec,
    config +
      `chunk_imports:
  main: [{chunk: data, module: copy}, {chunk: data}]
  data: [{module: copy}]
`
  );
  const authored = attempt("authored", "imports: [{chunk: data}]\n");
  certified(authored);
  for (const base of [dir, authored.out]) {
    const api = await import(path.join(base, "entry.mjs"));
    assert.deepEqual(Object.keys(api), ["here", "snapshot", "state"]);
    assert.equal(api.snapshot, api.state);
    assert.equal(api.here(), pathToFileURL(path.join(base, "data.mjs")).href);
  }
  assert.equal(authored.verdict.renames[0].module, "data/copy.mjs");
  assert.equal(authored.verdict.renames[0].to, "saved");
  const empty = attempt("explicit-empty", "imports: []\n");
  assert.equal(empty.status, 1, JSON.stringify(empty.verdict));
  assert.match(empty.verdict.reason, /missing data\.mjs/);
  assert.equal(existsSync(empty.out), false);
  const locked = attempt("locked", "imports: [{chunk: main}]\n");
  assert.equal(locked.status, 1, JSON.stringify(locked.verdict));
  assert.match(locked.verdict.reason, /missing data\.mjs/);
  assert.equal(existsSync(locked.out), false);
});

test("an authored rename can reuse a vacated name unless a nested binding captures its use", async () => {
  const root = path.join(tmp, "vacated-name");
  const entry = path.join(root, "main.js");
  const spec = path.join(root, "config.yaml");
  const owners = path.join(root, "modules");
  mkdirSync(owners, { recursive: true });
  writeFileSync(path.join(root, "js-files.txt"), "main.js\n");
  writeFileSync(
    spec,
    `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [owner]}
chunk_imports: {main: [{module: owner}]}
`
  );
  function split(label, vacate, reader) {
    writeFileSync(entry, `const x = 2; const z = 7; export function pick${reader}\n`);
    writeFileSync(
      path.join(owners, "owner.yaml"),
      `imports: []
members:
  - {${vacate ? "name: y, " : ""}selector: {binding: {name: x}}}
  - {name: x, selector: {binding: {name: z}}}
  - {selector: {binding: {name: pick}}}
`
    );
    return run(label, { entry, spec, owners, flags: ["--host-promise", "ecmascript", "--renames=on"] });
  }

  const reader = "(second) { return second ? z : x; }";
  const good = split("vacated", true, reader);
  certified(good);
  assert.deepEqual(
    good.verdict.renames.map(({ binding, to }) => [binding, to]),
    [
      ["x", "y"],
      ["z", "x"],
    ]
  );
  const owner = readFileSync(path.join(good.out, "main/owner.mjs"), "utf8");
  assert.match(owner, /\bconst\s+y\s*=\s*2\b/);
  assert.match(owner, /\bconst\s+x\s*=\s*7\b/);
  for (const dir of [root, good.out]) {
    const api = await load(dir, "main.js");
    assert.deepEqual(Object.keys(api), ["pick"]);
    assert.deepEqual([api.pick(false), api.pick(true)], [2, 7]);
  }

  for (const bad of [
    split("still-occupied", false, reader),
    split("would-capture", true, "(x) { return x ? z : 2; }"),
  ]) {
    assert.equal(bad.status, 1, JSON.stringify(bad.verdict));
    assert.match(bad.verdict.reason, /`x` already names a binding/);
    assert.equal(existsSync(bad.out), false);
  }
});

test("a provider continuation reaches the entry's named owners regardless of chunk ID order", async () => {
  const dir = path.join(tmp, "provider-order");
  const owners = path.join(dir, "modules");
  const spec = path.join(dir, "config.yaml");
  const entry = path.join(dir, "main.js");
  const pin = (folder, name, imports) => {
    mkdirSync(path.join(owners, folder), { recursive: true });
    writeFileSync(
      path.join(owners, folder, name + ".yaml"),
      `members: [{selector: {binding: {name: ${name}}}}]\n` + (imports === undefined ? "" : `imports: ${imports}\n`)
    );
  };
  pin("main", "named");
  pin("provider", "copy");
  writeFileSync(path.join(dir, "js-files.txt"), "main.js\ndata.mjs\n");
  writeFileSync(path.join(dir, "data.mjs"), "const state = {value: 42}; export const copy = state; export {state};");
  writeFileSync(entry, 'import {copy} from "./data.mjs"; const a = copy; const named = a; export const end = named;');
  const original = await load(dir, "main.js");
  assert.equal(original.end.value, 42);

  const split = (provider, name = "provider-" + provider) =>
    run(name, {
      entry,
      spec,
      owners,
      flags: ["--host-promise", "ecmascript", "--lower-all"],
      selectorFlags: ["--chunk", provider + "=data.mjs"],
    });

  writeFileSync(
    spec,
    `main_chunk_id: main
module_roots: {main: main, provider: before}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: catchall_file, target: rest, split_intervals: true}, before: {kind: inline_in_entry}}
import_order: {main: [rest, named], before: [copy]}
`
  );
  refusedEarlyRead(split("before", "provider-omitted"), [4, 5], {
    "data.mjs": ["before/copy.mjs"],
    "main.js": ["data.mjs", "main/rest.mjs", "main/named.mjs", "main/rest-part-3.mjs"],
  });

  pin("main", "named", "[{module: a}]");
  pin("main", "end", "[{module: named}]");
  for (const provider of ["before", "zafter"]) {
    pin("provider", "copy", `[{chunk: ${provider}}]`);
    pin("main", "a", `[{chunk: ${provider}}]`);
    writeFileSync(
      spec,
      `main_chunk_id: main
module_roots: {main: main, provider: ${provider}}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}, ${provider}: {kind: inline_in_entry}}
import_order: {main: [a, named, end], ${provider}: [copy]}
chunk_imports:
  main: [{chunk: ${provider}, module: copy}, {chunk: ${provider}}, {module: a}, {module: named}, {module: end}]
  ${provider}: [{module: copy}]
`
    );
    const result = split(provider);
    certified(result);
    assert.deepEqual(
      result.verdict.modules.toSorted(),
      ["data.mjs", "main.js", "main/named.mjs", "main/a.mjs", "main/end.mjs", provider + "/copy.mjs"].sort()
    );
    const emitted = await load(result.out, "main.js");
    assert.equal(emitted.end.value, original.end.value);
    assert.equal(emitted.end, (await load(result.out, "data.mjs")).state);
  }
  // An explicit empty row cannot omit the entry's provider.
  writeFileSync(spec, readFileSync(spec, "utf8").replace(/^ {2}main: \[.*\]/m, "  main: []"));
  const fixed = split("zafter", "provider-fixed");
  assert.equal(fixed.status, 1, JSON.stringify(fixed.verdict));
  assert.match(fixed.verdict.reason, /imports: missing/);
  assert.equal(existsSync(fixed.out), false);
});

test("a trailing export list selects a factory independently of template names", async () => {
  const root = path.join(tmp, "factories");
  const entry = path.join(root, "main.js");
  const spec = path.join(root, "config.yaml");
  const owners = path.join(root, "modules");
  mkdirSync(path.join(owners, "main"), { recursive: true });
  writeFileSync(
    entry,
    "function q(x){return x()} function a(){return 1} function b(){return 2} function f(){return q(a)} function g(){return q(b)} export {f as first, g as second};"
  );
  writeFileSync(path.join(owners, "main/apply.yaml"), "imports: []\nmembers: [{selector: {binding: {name: q}}}]");
  writeFileSync(
    path.join(owners, "main/factories.yaml"),
    `imports: [{module: apply}, {module: picked}, {module: other}]
members: [{selector: {export: first}}, {selector: {export: second}}]
`
  );
  function layout(name, requests) {
    writeFileSync(
      spec,
      `main_chunk_id: main
module_roots: {main: main}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [apply, picked, other, factories]}
chunk_imports: {main: ${moduleImports(requests)}}
`
    );
    writeFileSync(
      path.join(owners, "main/other.yaml"),
      `imports: []
members: [{selector: {binding: {name: ${name}}}}]
`
    );
  }
  const split = (tag, local, clause = "") => {
    const pattern = "function " + local + "() { return apply(arg); } " + clause;
    writeFileSync(
      path.join(owners, "main/picked.yaml"),
      "imports: []\nsource_matches:\n  - match: '" + pattern + "'\n    bindings: [arg]\n"
    );
    return run("factory-" + tag, { entry, owners, spec, flags: ["--renames=on"] });
  };
  const first = ["apply", "picked", "other", "factories"];
  const second = ["apply", "other", "picked", "factories"];
  for (const [local, pub, unit, helper, unpicked, requests] of [
    ["plain", "first", 1, "a", "b", first],
    ["plain", "second", 2, "b", "a", second],
    ["first", "second", 2, "b", "a", second],
  ]) {
    layout(unpicked, requests);
    const good = split(local + pub, local, "export {" + local + " as " + pub + "};");
    certified(good);
    const picked = good.verdict.moves.find((m) => m.owner === "picked");
    assert.deepEqual(picked.members, { [unit]: { [helper]: "arg" } });
    const api = await load(good.out, "main.js");
    assert.deepEqual([api.first(), api.second()], [1, 2]);
  }
  layout("a", second);
  const refused = (tag, local, clause, reason) => {
    const bad = split(tag, local, clause);
    assert.equal(bad.status, 1, JSON.stringify(bad.verdict));
    assert.match(bad.verdict.reason, reason);
    assert.equal(existsSync(bad.out), false);
  };
  for (const local of ["plain", "first", "second"]) refused(local, local, "", /ambiguous/);
  refused("missing", "f", "export {f as absent};", /missing public export/);
  refused("conflict", "f", "export {f as first,f as second};", /conflicting export/);
  refused("empty", "f", "export {};", /nonempty trailing/);
  refused("foreign", "f", 'export {f as second} from "other";', /re-export/);
  writeFileSync(entry, readFileSync(entry, "utf8") + "export {b as publicHelper};");
  refused("public", "f", "export {f as second};", /projected binding b is public/);
});
