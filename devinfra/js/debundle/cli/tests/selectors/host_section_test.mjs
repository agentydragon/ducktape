import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import {
  certifyEquivalence,
  certifyStartup,
  hostFlags,
  movedLeaf,
  placement,
  stageMove,
  strictRefusal,
} from "../../check_move.mjs";

const section = { modules: ["node:path"], import_meta: { env: "absent" } };

function stage(entry = "entry.mjs") {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-section-"));
  const source = path.join(root, "graph", entry);
  mkdirSync(path.dirname(source), { recursive: true });
  writeFileSync(source, 'import "node:path";\nconst mode = import.meta.env;\nexport { mode };\n');
  const modules = path.join(root, "modules");
  mkdirSync(modules);
  writeFileSync(
    path.join(modules, "mode.yaml"),
    "imports: []\nmembers: [{ selector: { binding: { name: mode, kind: variable_declarator } } }]\n"
  );
  const spec = (name, host) => {
    const config = path.join(root, name);
    writeFileSync(
      config,
      `main_chunk_id: main
inputs: { root: ., js_list_path: js-files.txt }
chunks:
  main:
    unassigned_mode: { kind: inline_in_entry }
    import_order: [mode]
    imports: [{ chunk: node_path }, { module: mode }]
  node_path:
    unassigned_mode: { kind: inline_in_entry }
    imports: []
${host ? `host: ${JSON.stringify(host)}\n` : ""}`
    );
    return [
      "--spec-config",
      config,
      "--modules-root",
      modules,
      "--chunk",
      `main=${entry}`,
      "--chunk",
      "node_path=node:path",
    ];
  };
  return { source, spec, root, out: path.join(root, "out") };
}

test("a spec supplies its host facts, and its main chunk's path the graph root", () => {
  const { source, spec, out } = stage("workers/entry.mjs");
  const verdict = certifyEquivalence([...spec("spec.yaml", section), source, out]);
  assert.equal(verdict.entry, "workers/entry.mjs");
  assert.deepEqual(verdict.hostModules, ["node:path"]);
  assert.deepEqual(
    verdict.hostPromises.map(({ id }) => id),
    ["import-meta-absent-env"]
  );
});

test("a fact that the section leaves out is not assumed", () => {
  for (const [host, reason] of [
    [undefined, /`modules` in the `host` section/],
    [{ modules: ["node:path"] }, /uses import\(\) or import\.meta and must stay/],
  ]) {
    const { source, spec, out } = stage();
    assert.match(certifyEquivalence([...spec("spec.yaml", host), source, out], 1).reason, reason);
  }
});

test("flags for an input without a spec are refused beside one", () => {
  const { source, spec, root, out } = stage();
  for (const [flags, reason] of [
    [hostFlags(section), /--host is for an input without a spec/],
    [["--graph-root", path.join(root, "graph")], /--graph-root is for an input without a spec/],
  ]) {
    assert.match(strictRefusal([...flags, ...spec("spec.yaml", section), source, out]).reason, reason);
  }
});

test("trials on one graph need the same section", () => {
  const { source, spec, root } = stage();
  const batch = path.join(root, "batch.json");
  const rows = [spec("a.yaml", section), spec("b.yaml", { modules: ["node:path"] }), spec("c.yaml", section)];
  writeFileSync(batch, JSON.stringify(rows));
  const run = spawnSync(process.env.DEBUNDLE, ["--equivalence-only", "--trial-batch", batch, source], {
    encoding: "utf8",
  });
  assert.equal(run.status, 1, run.stderr);
  const verdicts = run.stdout
    .trim()
    .split("\n")
    .map((line) => JSON.parse(line));
  assert.deepEqual(
    verdicts.map(({ status }) => status),
    ["provisional", "rejected", "provisional"]
  );
  assert.match(verdicts[1].reason, /another `host` section/);
});

test("a check for an absent global can pass a statement that writes elsewhere", () => {
  const source = `let calls = 0;
    function start() { calls = 1; }
    start();
    const inNode = typeof process !== "undefined";
    export { calls, inNode };`;
  for (const [flags, status] of [
    [hostFlags({ globals: { process: "absent" } }), 0],
    [[], 1],
  ]) {
    const { entry, operation, out } = stageMove(source, [3], {
      target: "moved.mjs",
      importOrder: [],
      imports: { "entry.mjs": ["moved.mjs"] },
    });
    certifyEquivalence([...flags, entry, operation, out], status);
  }
});

test("a read of an absent Window property can pass a statement that writes elsewhere", () => {
  const source = `let calls = 0;
    function start() { calls = 1; }
    start();
    const inNode = window.process !== undefined;
    export { calls, inNode };`;
  for (const [builtins, status] of [
    [["ecmascript", "window"], 0],
    [["ecmascript"], 1],
  ]) {
    const { entry, operation, out } = stageMove(source, [3], {
      target: "moved.mjs",
      importOrder: [],
      imports: { "entry.mjs": ["moved.mjs"] },
    });
    certifyEquivalence([...hostFlags({ builtins, globals: { process: "absent" } }), entry, operation, out], status);
  }
});

test("a refusal names the lines that would let the checker follow the statement", () => {
  const prefix = `let calls = 0;
    function start() { calls = 1; }
    start();`;
  for (const [statement, given, missing] of [
    ["const it = Object.prototype.isPrototypeOf;", {}, { builtins: ["ecmascript"] }],
    ['const it = typeof process !== "undefined";', {}, { globals: { process: "absent" } }],
    ['const it = typeof process !== "undefined";', { builtins: ["ecmascript"] }, { globals: { process: "absent" } }],
    ["const it = window.document;", {}, { builtins: ["ecmascript", "window"] }],
    ['const it = typeof document !== "undefined";', {}, { builtins: ["ecmascript", "window"] }],
    ["const it = typeof Symbol;", {}, { builtins: ["ecmascript"] }],
    [
      'const it = typeof process === "undefined" ? Object.prototype.isPrototypeOf : 0;',
      {},
      { builtins: ["ecmascript"], globals: { process: "absent" } },
    ],
    ["const it = mystery();", {}, undefined],
  ]) {
    const source = `${prefix}\n${statement}\nexport { calls, it };`;
    const { entry, operation, out } = stageMove(source, [3], {
      target: "moved.mjs",
      importOrder: [],
      imports: { "entry.mjs": ["moved.mjs"] },
    });
    const { reason, refusal } = certifyEquivalence([...hostFlags(given), entry, operation, out], 1);
    assert.ok(refusal.scheduleFailure, reason);
    assert.deepEqual(refusal.scheduleFailure.missingHostLines, missing, reason);
    if (missing) certifyEquivalence([...hostFlags({ ...given, ...missing }), entry, operation, out]);
  }
});

test("a stopped reference run names the line that answers its last read", () => {
  for (const [statement, given, missing] of [
    ["const it = Object.prototype.isPrototypeOf;", {}, { builtins: ["ecmascript"] }],
    ["const it = window;", {}, { builtins: ["ecmascript", "window"] }],
    ["const it = window;", { builtins: ["ecmascript"] }, { builtins: ["ecmascript", "window"] }],
    ["const it = typeof document;", {}, { builtins: ["ecmascript", "window"] }],
    ["const it = typeof process;", {}, { globals: { process: "absent" } }],
    ["const it = globalThis.process;", { builtins: ["ecmascript"] }, { globals: { process: "absent" } }],
    ["const it = window.process;", { builtins: ["ecmascript", "window"] }, { globals: { process: "absent" } }],
    ["const it = mystery;", {}, undefined],
    ["const it = window.document.mystery;", { builtins: ["ecmascript", "window"] }, undefined],
  ]) {
    const { entry, operation, out } = stageMove(`const five = 5;\n${statement}\nexport { five, it };`, [0], movedLeaf);
    const check = [entry, operation, out];
    const { reason, reference, startupBlocker } = strictRefusal([...hostFlags(given), ...check]);
    assert.equal(startupBlocker, "reference-world", reason);
    assert.deepEqual(reference.missingHostLines, missing, reason);
    assert.equal(reason.includes("`host` section"), missing !== undefined, reason);
    const preview = placement([...hostFlags(given), entry, operation, `${out}-preview`]);
    assert.deepEqual(preview.reference.missingHostLines, missing);
    if (missing) certifyStartup([...hostFlags({ ...given, ...missing }), ...check]);
  }
});

test("the lines that a refusal names for import() and import.meta let the unit move", () => {
  for (const [use, movable] of [
    ["import.meta.env", true],
    ['import.meta.require("/lib/native.node")', true],
    ["import.meta.url", true],
    ['import("node:fs")', true],
    ['[import.meta.env, import("node:fs")]', true],
    ["import.meta", false],
    ["import(name)", false],
  ]) {
    const { entry, operation, out } = stageMove(`const load = (name) => ${use};\nexport { load };`, [0], {
      target: "lib/moved.mjs",
      importOrder: [],
      imports: { "entry.mjs": ["lib/moved.mjs"] },
    });
    const { reason } = certifyEquivalence([entry, operation, out], 1);
    const lines = [...reason.matchAll(/`((?:import_meta|modules): [^`]*)`/g)].map(([, line]) => line);
    assert.equal(lines.length > 0, movable, reason);
    if (movable) {
      const host = path.join(path.dirname(entry), "host.yaml");
      writeFileSync(host, `host:\n${lines.map((line) => `  ${line}\n`).join("")}`);
      certifyEquivalence(["--host", host, entry, operation, out]);
    }
  }
});

test("the verdict says which entries of the section the check needed", () => {
  const source = `let calls = 0;
    function start() { calls = 1; }
    start();
    const inNode = typeof process !== "undefined";
    const mode = () => import.meta.env;
    const load = () => import("node:os");
    export { calls, inNode, mode, load };`;
  const used = { globals: { process: "absent" }, import_meta: { env: "absent" }, modules: ["node:os"] };
  const check = (section) => {
    const { entry, operation, out } = stageMove(source, [3], {
      target: "moved.mjs",
      importOrder: [],
      imports: { "entry.mjs": ["moved.mjs"] },
    });
    const { hostEntries, warnings = [] } = certifyEquivalence([...hostFlags(section), entry, operation, out]);
    const unused = hostEntries.filter((row) => !row.used).map((row) => `${row.key}: ${row.entry}`);
    assert.equal(warnings.filter(({ kind }) => kind === "host-lines-unused").length, unused.length > 0 ? 1 : 0);
    return unused;
  };
  assert.deepEqual(check(used), []);
  assert.deepEqual(
    check({
      builtins: ["ecmascript"],
      globals: { ...used.globals, window: "absent" },
      import_meta: { ...used.import_meta, dirname: "absent", resolve: "by_path" },
      modules: ["node:os", "node:fs"],
      root_url: "/app/",
    }).toSorted(),
    [
      "builtins: ecmascript",
      "globals: window",
      "import_meta: dirname",
      "import_meta: resolve",
      "modules: node:fs",
      "root_url: /app/",
    ]
  );
});
