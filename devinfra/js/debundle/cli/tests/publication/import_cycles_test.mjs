import assert from "node:assert/strict";
import { cpSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
import { runDebundle } from "../../check_move.mjs";
import { chunkImport, moduleImport, qualifiedImport, writePublicationSpec } from "./spec_helper.mjs";

const fixtures = path.join(import.meta.dirname, "../../fixtures", "import_cycles");
const tmp = process.env.TEST_TMPDIR;
const logChunk = { id: "log", file: "log.mjs", roots: [], importOrder: [], imports: [] };

function split(name, { run = name, flags = [], chunks, modules, edit = () => {}, source = "entry.mjs" }) {
  const input = path.join(tmp, `${run}-input`);
  cpSync(path.join(fixtures, name), input, { recursive: true, dereference: true });
  if (!existsSync(path.join(input, "log.mjs"))) cpSync(path.join(fixtures, "log.mjs"), path.join(input, "log.mjs"));
  edit(input);
  const authored = writePublicationSpec(input, { chunks, modules });
  const out = path.join(tmp, `${run}-out`);
  const result = runDebundle([...flags, ...authored.args(out)]);
  return { input, out, result };
}

const execute = (tree) =>
  spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      "await import(process.argv[1]); const { log } = await import(process.argv[2]); for (const line of log) console.log(line);",
      pathToFileURL(path.join(tree, "entry.mjs")).href,
      pathToFileURL(path.join(tree, "log.mjs")).href,
    ],
    { encoding: "utf8" }
  );

function assertCertified(result) {
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return verdict;
}

const hoistedSpec = {
  chunks: [
    {
      id: "main",
      file: "entry.mjs",
      roots: ["main"],
      importOrder: ["parity"],
      imports: [chunkImport("log"), chunkImport("odd"), moduleImport("parity")],
    },
    logChunk,
    {
      id: "odd",
      file: "odd.mjs",
      roots: ["odd"],
      importOrder: ["odd-impl"],
      imports: [chunkImport("log"), chunkImport("main"), qualifiedImport("main", "parity"), moduleImport("odd-impl")],
    },
  ],
  modules: [
    { root: "main", name: "parity", members: ["even"], imports: [chunkImport("odd")] },
    {
      root: "odd",
      name: "odd-impl",
      members: ["odd"],
      imports: [chunkImport("main"), qualifiedImport("main", "parity")],
    },
  ],
};

for (const [name, modules, output, spec] of [
  [
    "hoisted",
    ["entry.mjs", "log.mjs", "main/parity.mjs", "odd.mjs", "odd/odd-impl.mjs"],
    "odd true\nentry 4 true\n",
    hoistedSpec,
  ],
  [
    "lazy_const",
    ["entry.mjs", "log.mjs", "main/describe.mjs"],
    "items: 3\n",
    {
      chunks: [
        {
          id: "main",
          file: "entry.mjs",
          roots: ["main"],
          importOrder: ["describe"],
          imports: [chunkImport("log"), moduleImport("describe")],
        },
        logChunk,
      ],
      modules: [{ root: "main", name: "describe", members: ["describe"], imports: [chunkImport("main")] }],
    },
  ],
  [
    "constructor",
    ["entry.mjs", "log.mjs", "main/factory.mjs"],
    "true\n",
    {
      chunks: [
        {
          id: "main",
          file: "entry.mjs",
          roots: ["main"],
          importOrder: ["factory"],
          imports: [chunkImport("log"), moduleImport("factory")],
        },
        logChunk,
      ],
      modules: [{ root: "main", name: "factory", members: ["make"], imports: [chunkImport("main")] }],
    },
  ],
  [
    "facade",
    ["entry.mjs", "log.mjs", "main/describe.mjs", "main/main.mjs"],
    "items: 3\n",
    {
      chunks: [
        {
          id: "main",
          file: "entry.mjs",
          roots: ["main"],
          importOrder: ["main", "describe"],
          imports: [chunkImport("log"), moduleImport("main"), moduleImport("describe")],
        },
        logChunk,
      ],
      modules: [
        { root: "main", name: "main", members: ["label", "count"], imports: [] },
        { root: "main", name: "describe", members: ["describe"], imports: [moduleImport("main")] },
      ],
    },
  ],
]) {
  test(`accept the ${name} import cycle with the original Node behaviour`, () => {
    const { input, out, result } = split(name, spec);
    assert.deepEqual(assertCertified(result).modules.sort(), modules);
    assert.equal(execute(input).stdout, output);
    assert.equal(execute(out).stdout, output);
  });
}

test("a moved function observes the same binding from either root of a cycle", () => {
  const { input, out, result } = split("cycle_root", {
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: ["main"],
        importOrder: ["reader"],
        imports: [chunkImport("log"), chunkImport("state"), moduleImport("reader")],
      },
      logChunk,
      { id: "state", file: "state.mjs", roots: ["state"], importOrder: [], imports: [chunkImport("main")] },
    ],
    modules: [{ root: "main", name: "reader", members: ["read"], imports: [chunkImport("state")] }],
  });
  assert.deepEqual(assertCertified(result).modules.sort(), ["entry.mjs", "log.mjs", "main/reader.mjs", "state.mjs"]);
  for (const tree of [input, out]) {
    assert.equal(execute(tree).stdout, "ready ready\n");
    const early = spawnSync(process.execPath, [path.join(tree, "state.mjs")], { encoding: "utf8" });
    assert.equal(early.status, 1, early.stderr);
    assert.match(early.stderr, /ReferenceError: Cannot access 'value' before initialization/);
  }
});

test("refuse a cycle that silently snapshots a hoisted var before assignment", async () => {
  const refused = split("snapshot", {
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: ["main"],
        importOrder: ["snapshot"],
        imports: [moduleImport("snapshot")],
      },
    ],
    modules: [{ root: "main", name: "snapshot", members: ["snapshot"], imports: [chunkImport("main")] }],
  });
  assert.equal(refused.result.status, 1, refused.result.stdout + refused.result.stderr);
  assert.equal(JSON.parse(refused.result.stdout).status, "rejected");
  assert.equal(existsSync(refused.out), false);

  const safe = split("snapshot", {
    run: "with-initializer",
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: ["main"],
        importOrder: ["snapshot"],
        imports: [moduleImport("snapshot")],
      },
    ],
    modules: [{ root: "main", name: "snapshot", members: ["value", "snapshot"], imports: [] }],
  });
  assert.equal(safe.result.status, 0, safe.result.stdout + safe.result.stderr);
  const { value, snapshot } = await import(pathToFileURL(path.join(safe.out, "entry.mjs")));
  assert.equal(value, 1);
  assert.equal(snapshot.value, value);
});

test("refuse a cycle that would read a const before its initialization", () => {
  const { out, result } = split("early_read", {
    chunks: [
      { id: "main", file: "entry.mjs", roots: ["main"], importOrder: ["doubled"], imports: [moduleImport("doubled")] },
    ],
    modules: [{ root: "main", name: "doubled", members: ["doubled"], imports: [chunkImport("main")] }],
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.ok(JSON.parse(result.stdout).refusal.scheduleFailure, JSON.parse(result.stdout).reason);
  assert.equal(existsSync(out), false);
});

test("refuse moving the factory call before its var constructor is assigned", () => {
  const { out, result } = split("constructor", {
    run: "eager-call",
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: ["main"],
        importOrder: ["factory"],
        imports: [chunkImport("log"), moduleImport("factory")],
      },
      logChunk,
    ],
    modules: [{ root: "main", name: "factory", members: ["make", "point"], imports: [chunkImport("main")] }],
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.ok(JSON.parse(result.stdout).refusal.scheduleFailure, JSON.parse(result.stdout).reason);
  assert.equal(existsSync(out), false);
});

test("refuse a lazy read of a binding the entry does not export", () => {
  const { out, result } = split("facade", {
    run: "private-lazy",
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: ["main"],
        importOrder: ["describe"],
        imports: [chunkImport("log"), moduleImport("describe")],
      },
      logChunk,
    ],
    modules: [{ root: "main", name: "describe", members: ["describe"], imports: [chunkImport("main")] }],
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /entry exports resolve to different linked cells/);
  assert.equal(existsSync(out), false);
});

test("refuse a top-level await in a cycle, whose asynchronous order the model omits", () => {
  const { out, result } = split("hoisted", {
    run: "top-level-await",
    ...hoistedSpec,
    edit(input) {
      const odd = path.join(input, "odd.mjs");
      writeFileSync(odd, readFileSync(odd, "utf8") + "await 0;\n");
    },
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /await/);
  assert.equal(existsSync(out), false);
});
