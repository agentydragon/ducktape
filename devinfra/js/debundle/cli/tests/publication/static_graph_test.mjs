import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runDebundle } from "../../check_move.mjs";
import { chunkImport, moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const fixtures = path.join(import.meta.dirname, "../../fixtures");
const tmp = process.env.TEST_TMPDIR;

function copyInput(name, fixture = "static_graph") {
  const dir = path.join(tmp, name);
  cpSync(path.join(fixtures, fixture), dir, { recursive: true, dereference: true });
  return dir;
}

function split(input, out, { entry = "consumer.mjs", flags = [], chunks, modules } = {}) {
  const ownerNames = modules.map(({ name }) => name);
  const authored = writePublicationSpec(input, {
    chunks: chunks ?? [
      { id: "main", file: entry, roots: [], importOrder: ownerNames, imports: ownerNames.map(moduleImport) },
    ],
    modules,
  });
  return runDebundle([...flags, ...authored.args(out)]);
}

const graphModules = [
  {
    root: "provider",
    name: "shared/next-value",
    members: ["nextValue"],
    imports: [],
  },
  {
    root: "api",
    name: "shared/advance",
    members: ["advance"],
    imports: [moduleImport("shared/tick")],
  },
  {
    root: "api",
    name: "shared/tick",
    members: ["tick"],
    imports: [chunkImport("provider")],
  },
];

const graphChunks = [
  {
    id: "main",
    file: "consumer.mjs",
    roots: ["main"],
    importOrder: [],
    imports: [chunkImport("before"), chunkImport("state"), chunkImport("api")],
  },
  { id: "before", file: "before.mjs", roots: ["before"], importOrder: [], imports: [chunkImport("state")] },
  { id: "state", file: "state.mjs", roots: ["state"], importOrder: [], imports: [] },
  {
    id: "api",
    file: "lib/api.mjs",
    roots: ["api"],
    importOrder: ["shared/advance", "shared/tick"],
    imports: [
      chunkImport("before"),
      chunkImport("provider"),
      moduleImport("shared/advance"),
      moduleImport("shared/tick"),
    ],
  },
  {
    id: "provider",
    file: "lib/provider.mjs",
    roots: ["provider"],
    importOrder: ["shared/next-value"],
    imports: [chunkImport("state"), moduleImport("shared/next-value")],
  },
];

test("an all-outcomes placement with a stand-in cannot certify startup", () => {
  const input = copyInput("stand-in", "stand_in");
  const preview = path.join(tmp, "stand-in-preview");
  const placed = split(input, preview, {
    entry: "entry.mjs",
    flags: ["--placement-only"],
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: [],
        importOrder: ["scale"],
        imports: [chunkImport("dependency"), moduleImport("scale")],
      },
      { id: "dependency", file: "dependency.mjs", roots: [], importOrder: [], imports: [] },
    ],
    modules: [{ name: "scale", members: ["scale"], imports: [] }],
  });
  assert.equal(placed.status, 0, placed.stdout + placed.stderr);
  const verdict = JSON.parse(placed.stdout);
  assert.equal(verdict.mode, "placement_only");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(
    readFileSync(path.join(preview, "dependency.mjs")),
    readFileSync(path.join(input, "dependency.mjs"))
  );
  const execute = (tree) => execFileSync(process.execPath, [path.join(tree, "entry.mjs")], { encoding: "utf8" });
  assert.equal(execute(input), "total 18\n");
  assert.equal(execute(preview), "total 18\n");

  // A checked-in array hole would trip eslint's no-sparse-arrays.
  const dependency = path.join(input, "dependency.mjs");
  const source = readFileSync(dependency, "utf8");
  writeFileSync(dependency, source.replace("(() => 2)?.();", "[, ...[2]];").replace("* parts;", "* parts[1];"));
  for (const flags of [[], ["--placement-only", "--lower-all"]]) {
    const out = path.join(tmp, flags.length ? "stand-in-lower-all" : "stand-in-certified");
    const refused = split(input, out, {
      entry: "entry.mjs",
      flags,
      chunks: [
        {
          id: "main",
          file: "entry.mjs",
          roots: [],
          importOrder: ["scale"],
          imports: [chunkImport("dependency"), moduleImport("scale")],
        },
        { id: "dependency", file: "dependency.mjs", roots: [], importOrder: [], imports: [] },
      ],
      modules: [{ name: "scale", members: ["scale"], imports: [] }],
    });
    assert.equal(refused.status, 1, refused.stdout + refused.stderr);
    assert.match(JSON.parse(refused.stdout).reason, /dependency\.mjs: statement 0: unsupported array hole/);
    assert.equal(existsSync(out), false);
  }
});

test("refuse direct eval in a stand-in before publication", () => {
  const input = copyInput("stand-in-direct-eval", "stand_in");
  writeFileSync(
    path.join(input, "dependency.mjs"),
    'export const total = 6; export function describe(value) { return eval("value"); }'
  );
  const out = path.join(tmp, "stand-in-eval-default");
  const refused = split(input, out, {
    entry: "entry.mjs",
    flags: ["--placement-only"],
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: [],
        importOrder: ["scale"],
        imports: [chunkImport("dependency"), moduleImport("scale")],
      },
      { id: "dependency", file: "dependency.mjs", roots: [], importOrder: [], imports: [] },
    ],
    modules: [{ name: "scale", members: ["scale"], imports: [] }],
  });
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /dependency\.mjs: scope resolution does not support direct `eval`/);
  assert.equal(existsSync(out), false);
});

test("the native printer terminates a statement whose former separator moved", async () => {
  const input = path.join(tmp, "native-printer-asi");
  mkdirSync(input);
  const entry = path.join(input, "entry.mjs");
  writeFileSync(
    entry,
    `/* 🧪 Source offsets count UTF-16 code units. */
let state = 0
if (true) /* keep */ state = 1
const separator = 2;
(() => { state += 2 })()
export { state }
`
  );
  const out = path.join(tmp, "native-printer-asi-out");
  const result = split(input, out, {
    entry: "entry.mjs",
    modules: [{ name: "separate", members: ["separator"], imports: [] }],
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/separate.mjs"]);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /if \(true\) \/\* keep \*\/ state = 1;\n\(\(\) =>/);
  const original = await import(pathToFileURL(entry));
  const emitted = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.equal(original.state, 3);
  assert.equal(emitted.state, original.state);
});

test("a snapshot cannot move before the conditional assignment it reads", async () => {
  const input = path.join(tmp, "conditional-snapshot");
  mkdirSync(input);
  const entry = path.join(input, "entry.mjs");
  writeFileSync(entry, "let value = 0; if (true) value = 1; export const snapshot = value;");
  assert.equal((await import(pathToFileURL(entry))).snapshot, 1);
  const out = path.join(tmp, "conditional-snapshot-out");
  const result = split(input, out, {
    entry: "entry.mjs",
    modules: [{ name: "snapshot", members: ["snapshot"], imports: [chunkImport("main")] }],
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  const refusal = JSON.parse(result.stdout);
  assert.ok(refusal.refusal.scheduleFailure, refusal.reason);
  assert.equal(refusal.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("a cyclic observer sees the exported var before it receives the hoisted function", async () => {
  const input = path.join(tmp, "cycle");
  mkdirSync(input);
  writeFileSync(
    path.join(input, "entry.mjs"),
    `import { early, read } from "./observer.mjs";
function ready() {}
var current = ready;
export { current };
export const initial = early;
export const same = read() === ready;
`
  );
  writeFileSync(
    path.join(input, "observer.mjs"),
    `import { current } from "./entry.mjs";
export const early = typeof current;
export function read() { return current; }
`
  );
  const observe = async (tree) => {
    const { initial, current, same } = await import(pathToFileURL(path.join(tree, "entry.mjs")));
    return [initial, typeof current, same];
  };
  const original = await observe(input);
  assert.deepEqual(original, ["undefined", "function", true]);

  const move = (order, out) => {
    const authored = writePublicationSpec(input, {
      chunks: [
        {
          id: "main",
          file: "entry.mjs",
          roots: ["main"],
          importOrder: ["setup"],
          imports: order.map((item) => (item === "setup.mjs" ? moduleImport("setup") : chunkImport("observer"))),
        },
        { id: "observer", file: "observer.mjs", roots: ["observer"], importOrder: [], imports: [chunkImport("main")] },
      ],
      modules: [{ root: "main", name: "setup", members: ["ready", "current"], imports: [chunkImport("observer")] }],
    });
    return runDebundle(["--lower-all", ...authored.args(out)]);
  };
  const published = path.join(tmp, "cycle-out");
  const accepted = move(["observer.mjs", "setup.mjs"], published);
  assert.equal(accepted.status, 0, accepted.stdout + accepted.stderr);
  assert.deepEqual(JSON.parse(accepted.stdout).modules.sort(), ["entry.mjs", "main/setup.mjs", "observer.mjs"]);
  assert.deepEqual(await observe(published), original);

  // Forward the hoisted function under the same public name. The final
  // value is identical, but the cyclic import sees it before the assignment.
  const wrong = path.join(tmp, "cycle-wrong-cell");
  cpSync(published, wrong, { recursive: true });
  const entry = path.join(wrong, "entry.mjs");
  const source = readFileSync(entry, "utf8");
  const changed = source.replace(/(export\s*\{[^}]*?)\bcurrent\b/, "$1ready as current");
  assert.notEqual(changed, source);
  writeFileSync(entry, changed);
  assert.deepEqual(await observe(wrong), ["function", "function", true]);
});

test("split a provider and importer while preserving startup order and the live export", async () => {
  const input = copyInput("source");
  // An unrelated sibling need not even parse.
  writeFileSync(path.join(input, "unreachable.mjs"), "this is invalid JavaScript");
  const out = path.join(tmp, "emitted");
  const result = split(input, out, { chunks: graphChunks, modules: graphModules });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.deepEqual(verdict.modules.sort(), [
    "before.mjs",
    "consumer.mjs",
    "lib/api.mjs",
    "lib/api/shared/advance.mjs",
    "lib/api/shared/tick.mjs",
    "lib/provider.mjs",
    "lib/provider/shared/next-value.mjs",
    "state.mjs",
  ]);
  for (const name of ["before.mjs", "consumer.mjs", "state.mjs"]) {
    assert.deepEqual(readFileSync(path.join(out, name)), readFileSync(path.join(input, name)));
  }
  const execute = (tree) => import(pathToFileURL(path.join(tree, "consumer.mjs")));
  const original = await execute(input);
  const consumer = await execute(out);
  assert.equal(
    original.trace,
    "before provider\nprovider ready 0\nconsumer starts 0\nafter first call 3\nafter second call 6\n"
  );
  assert.equal(consumer.trace, original.trace);
  assert.equal(original.current, 6);

  // The recorder must not force the provider to run after before.mjs.
  // Use fresh module URLs so both effects run again in the opposite order.
  const reversed = path.join(tmp, "provider-first");
  cpSync(out, reversed, { recursive: true });
  const entry = path.join(reversed, "consumer.mjs");
  writeFileSync(entry, 'import "./lib/provider.mjs";\n' + readFileSync(entry, "utf8"));
  assert.equal(
    (await execute(reversed)).trace,
    "provider ready 0\nbefore provider\nconsumer starts 0\nafter first call 3\nafter second call 6\n"
  );

  const nextValueModule = await import(pathToFileURL(path.join(out, "lib/provider/shared/next-value.mjs")));
  assert.deepEqual(Object.keys(nextValueModule), ["nextValue"]);
  assert.equal(nextValueModule.nextValue(20), 23);
  const api = await import(pathToFileURL(path.join(out, "lib/api.mjs")));
  const advanceModule = await import(pathToFileURL(path.join(out, "lib/api/shared/advance.mjs")));
  assert.strictEqual(api.advance, advanceModule.advance);
  assert.deepEqual(Object.keys(api), ["advance", "current"]);
  const provider = await import(pathToFileURL(path.join(out, "lib/provider.mjs")));
  assert.deepEqual(Object.keys(provider), ["advance", "current"]);
  assert.equal(consumer.current, 6);
  api.advance();
  assert.equal(consumer.current, 9);
  assert.equal(provider.current, consumer.current);
});

test("split a relative .js provider under an ESM package scope", async () => {
  const packageDir = path.join(tmp, "esm-package");
  mkdirSync(packageDir);
  writeFileSync(path.join(packageDir, "package.json"), '{"type":"module"}');
  const input = copyInput("esm-package/input", "js_graph");
  const out = path.join(packageDir, "emitted");
  const result = split(input, out, {
    entry: "entry.js",
    chunks: [
      { id: "main", file: "entry.js", roots: [], importOrder: [], imports: [chunkImport("provider")] },
      {
        id: "provider",
        file: "provider.js",
        roots: ["provider"],
        importOrder: ["seed"],
        imports: [moduleImport("seed")],
      },
    ],
    modules: [{ root: "provider", name: "seed", members: ["seed"], imports: [] }],
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.sort(), ["entry.js", "provider.js", "provider/seed.mjs"]);
  const observe = (tree) => import(pathToFileURL(path.join(tree, "entry.js")));
  assert.equal((await observe(input)).result, 42);
  assert.equal((await observe(out)).result, 42);
});

test("default source loading uses the native parser for full providers", async () => {
  const input = copyInput("native-source", "js_graph");
  writeFileSync(path.join(input, "package.json"), '{"type":"module"}');
  const entry = path.join(input, "entry.js");
  writeFileSync(entry, `#!/usr/bin/env node\r\n${readFileSync(entry, "utf8")}`);
  const out = path.join(tmp, "native-out");
  const result = split(input, out, {
    entry: "entry.js",
    flags: ["--lower-all"],
    chunks: [
      { id: "main", file: "entry.js", roots: [], importOrder: [], imports: [chunkImport("provider")] },
      {
        id: "provider",
        file: "provider.js",
        roots: ["provider"],
        importOrder: ["seed"],
        imports: [moduleImport("seed")],
      },
    ],
    modules: [{ root: "provider", name: "seed", members: ["seed"], imports: [] }],
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.sort(), ["entry.js", "provider.js", "provider/seed.mjs"]);
  assert.deepEqual(readFileSync(path.join(out, "entry.js")), readFileSync(entry));
  writeFileSync(path.join(out, "package.json"), '{"type":"module"}');
  assert.equal((await import(pathToFileURL(path.join(out, "entry.js")))).result, 42);

  writeFileSync(path.join(input, "provider.js"), 'export const seed = eval("42");');
  const refusedOut = path.join(tmp, "native-refused");
  const refused = split(input, refusedOut, {
    entry: "entry.js",
    flags: ["--lower-all"],
    chunks: [
      { id: "main", file: "entry.js", roots: [], importOrder: [], imports: [chunkImport("provider")] },
      {
        id: "provider",
        file: "provider.js",
        roots: ["provider"],
        importOrder: ["seed"],
        imports: [moduleImport("seed")],
      },
    ],
    modules: [{ root: "provider", name: "seed", members: ["seed"], imports: [] }],
  });
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /provider\.js: scope resolution does not support direct `eval`/);
  assert.equal(existsSync(refusedOut), false);
});

test("reject an import write inside a retained opaque function before publication", () => {
  const input = copyInput("verbatim-import-write", "js_graph");
  const entry = path.join(input, "entry.js");
  writeFileSync(entry, `${readFileSync(entry, "utf8")}\nfunction mutate() { while (true) { answer = 0; break; } }\n`);
  const out = path.join(tmp, "verbatim-write-out");
  const result = split(input, out, {
    entry: "entry.js",
    flags: ["--lower-all"],
    chunks: [
      { id: "main", file: "entry.js", roots: [], importOrder: [], imports: [chunkImport("provider")] },
      {
        id: "provider",
        file: "provider.js",
        roots: ["provider"],
        importOrder: ["seed"],
        imports: [moduleImport("seed")],
      },
    ],
    modules: [{ root: "provider", name: "seed", members: ["seed"], imports: [] }],
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.equal(JSON.parse(result.stdout).reason, "entry.js: assignment to imported binding answer");
  assert.equal(existsSync(out), false);
});

test("refuse a lazy move that would expand an original module namespace", () => {
  const input = copyInput("introduced-cycle");
  const out = path.join(tmp, "refused-introduced-cycle");
  const chunks = graphChunks.map((chunk) =>
    chunk.id === "api"
      ? {
          ...chunk,
          importOrder: ["shared/advance"],
          imports: [chunkImport("before"), chunkImport("provider"), moduleImport("shared/advance")],
        }
      : chunk
  );
  const modules = graphModules
    .filter(({ name }) => name !== "shared/tick")
    .map((module) => (module.name === "shared/advance" ? { ...module, imports: [chunkImport("api")] } : module));
  const result = split(input, out, { chunks, modules });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /entry exports resolve to different linked cells/);
  assert.equal(existsSync(out), false);
});

test("refuse moving a live binding while its original writer stays behind", () => {
  const input = copyInput("writer-left-behind");
  const out = path.join(tmp, "refused-writer-left-behind");
  const result = split(input, out, {
    chunks: [
      {
        id: "main",
        file: "consumer.mjs",
        roots: ["main"],
        importOrder: [],
        imports: [chunkImport("before"), chunkImport("state"), chunkImport("api")],
      },
      { id: "before", file: "before.mjs", roots: ["before"], importOrder: [], imports: [chunkImport("state")] },
      { id: "state", file: "state.mjs", roots: ["state"], importOrder: [], imports: [] },
      {
        id: "api",
        file: "lib/api.mjs",
        roots: ["api"],
        importOrder: [],
        imports: [chunkImport("before"), chunkImport("provider")],
      },
      {
        id: "provider",
        file: "lib/provider.mjs",
        roots: ["provider"],
        importOrder: ["current"],
        imports: [chunkImport("state"), moduleImport("current")],
      },
    ],
    modules: [{ root: "provider", name: "current", members: ["current"], imports: [] }],
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /assignment to imported binding current/);
  assert.equal(existsSync(out), false);
});

test("a single file keeps the relative logical entry name from its operation", async () => {
  const input = path.join(tmp, "singleton");
  mkdirSync(path.join(input, "lib"), { recursive: true });
  writeFileSync(
    path.join(input, "lib/provider.mjs"),
    `function nextValue(value) { return value + 3; }
     export let current = 0;
     export function advance() { current = nextValue(current); }`
  );
  const out = path.join(tmp, "emitted-singleton");
  const result = split(input, out, {
    entry: "lib/provider.mjs",
    modules: [{ name: "shared/next-value", members: ["nextValue"], imports: [] }],
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.deepEqual(verdict.modules.sort(), ["lib/main/shared/next-value.mjs", "lib/provider.mjs"]);
  for (const tree of [input, out]) {
    const provider = await import(pathToFileURL(path.join(tree, "lib/provider.mjs")));
    assert.equal(provider.current, 0);
    provider.advance();
    assert.equal(provider.current, 3);
  }
});

for (const [name, request, refusal] of [
  ["missing", "./missing.js", /no such file or directory.*file: .*missing\.js/s],
  ["bare", "node:fs", /`node:fs` is not a file of the input graph/],
  ["file-url", "file:///outside.mjs", /expected a relative module request/],
  ["outside", "../outside.js", /import leaves the module tree/],
  ["directory", "./directory.js", /expected a regular module file/],
  ["query", "./provider.js?load", /expected a module filename/],
  ["commonjs-extension", "./provider.cjs", /expected a local .mjs or .js dependency/],
]) {
  test(`refuse a ${name} dependency before publication`, () => {
    const input = copyInput(name);
    mkdirSync(path.join(input, "directory.js"));
    writeFileSync(path.join(input, "before.mjs"), `import ${JSON.stringify(request)};\n`);
    const out = path.join(tmp, `refused-${name}`);
    const result = split(input, out, { chunks: graphChunks, modules: graphModules });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, refusal);
    assert.equal(existsSync(out), false);
  });
}
