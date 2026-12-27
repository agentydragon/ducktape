import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyEquivalence, strictRefusal } from "../../check_move.mjs";
import { chunkImport, moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const tmp = process.env.TEST_TMPDIR;

function stage(
  source,
  members,
  {
    target = "moved",
    importOrder = [target],
    entryImports = [moduleImport(target)],
    moduleImports = [],
    sourceMatches = [],
    host,
    hostChunks = [],
  } = {}
) {
  const root = mkdtempSync(path.join(tmp, "host-modules-"));
  writeFileSync(path.join(root, "entry.mjs"), source);
  const chunks = [
    {
      id: "main",
      file: "entry.mjs",
      roots: ["main"],
      importOrder,
      imports: [
        ...entryImports,
        ...hostChunks
          .map((chunk) => chunkImport(chunk.id))
          .filter((candidate) => !entryImports.some(({ chunk: id }) => id === candidate.chunk)),
      ],
    },
    ...hostChunks.map((chunk) => ({ roots: [], importOrder: [], imports: [], ...chunk })),
  ];
  const spec = writePublicationSpec(root, {
    host,
    chunks,
    modules: [{ root: "main", name: target, members, sourceMatches, imports: moduleImports }],
  });
  return {
    root,
    entry: path.join(root, "entry.mjs"),
    out: path.join(root, "out"),
    args: spec.args(path.join(root, "out")),
  };
}

function hostOptions(modules) {
  return { host: { modules } };
}

function hostChunks(modules) {
  return modules.map((name) => ({
    id:
      name.startsWith("node:") || name.startsWith("bun:")
        ? name.replaceAll(":", "_").replaceAll("/", "_")
        : `host_${name.replaceAll(":", "_").replaceAll("/", "_")}`,
    module: name.startsWith("node:") || name.startsWith("bun:") ? name : `host:${name}`,
  }));
}

function hostImports(modules) {
  return hostChunks(modules).map(({ id }) => chunkImport(id));
}

test("move functions that use named, default and namespace imports of host modules", () => {
  const source = `import { basename as base, sep } from "node:path";
    import * as paths from "node:path";
    import system, { EOL } from "os";
    import "node:events";
    function name(p) { return base(p) + sep; }
    function directory(p) { return paths.dirname(p) + (system.EOL === EOL); }
    export const seen = [name("/a/b"), directory("/a/b")];
    export { name };`;
  const hosts = ["node:path", "os", "node:events"];
  const staged = stage(source, ["name", "directory"], {
    target: "lib/moved",
    importOrder: ["lib/moved"],
    entryImports: [
      chunkImport("node_path"),
      chunkImport("host_os"),
      chunkImport("node_events"),
      moduleImport("lib/moved"),
    ],
    moduleImports: [chunkImport("node_path"), chunkImport("host_os")],
    hostChunks: hostChunks(hosts),
    ...hostOptions(hosts),
  });
  const verdict = certifyEquivalence(staged.args);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/lib/moved.mjs"]);
  assert.deepEqual(verdict.hostModules, hosts);
  const moved = readFileSync(path.join(staged.out, "main/lib/moved.mjs"), "utf8");
  assert.deepEqual(
    [...moved.matchAll(/from "([^"]+)"/g)].map((m) => m[1]),
    ["node:path", "node:path", "os"]
  );
  for (const file of [staged.entry, path.join(staged.out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { seen: ["b/", "/atrue"] } });
  }
});

test("refuse a host module that the host section does not name", () => {
  const staged = stage('import "node:path"; const a = 1; export { a };', ["a"], {
    entryImports: [chunkImport("node_path"), moduleImport("moved")],
    host: { modules: [] },
    hostChunks: hostChunks(["node:path"]),
  });
  assert.match(strictRefusal(staged.args).reason, /`node:path` is not a file of the input graph; add it to `modules`/);
  assert.equal(existsSync(staged.out), false);
});

function refuse(source, members, layout, reason) {
  const staged = stage(source, members, layout);
  const verdict = certifyEquivalence(staged.args, 1);
  assert.match(verdict.reason, reason);
}

test("refuse an effect moved ahead of a host module's evaluation", () => {
  refuse(
    'import "node:path"; globalThis.effect = 1;',
    [],
    {
      target: "moved",
      sourceMatches: [{ match: "globalThis.effect = 1;", claim_statement: true }],
      entryImports: [moduleImport("moved"), chunkImport("node_path")],
      hostChunks: hostChunks(["node:path"]),
      ...hostOptions(["node:path"]),
    },
    /may change places/
  );
});

test("refuse a read of a host export moved ahead of unknown code", () => {
  refuse(
    'import { sep } from "node:path"; globalThis.hook?.(); const seen = sep; export { seen };',
    ["seen"],
    {
      entryImports: [chunkImport("node_path"), moduleImport("moved")],
      moduleImports: hostImports(["node:path"]),
      hostChunks: hostChunks(["node:path"]),
      ...hostOptions(["node:path"]),
    },
    /statement 2 of entry\.mjs \(`seen`\) may move past statement 1 of entry\.mjs/
  );
});

test("refuse to move the unit that stands for a host module", () => {
  const staged = stage(
    'import { sep } from "node:path"; const a = 1; export { a, sep };',
    [{ binding: { name: "sep", kind: "import_specifier" } }],
    {
      target: "moved",
      entryImports: [chunkImport("node_path")],
      moduleImports: [chunkImport("node_path")],
      hostChunks: hostChunks(["node:path"]),
      ...hostOptions(["node:path"]),
    }
  );
  const verdict = certifyEquivalence(staged.args, 1);
  assert.match(verdict.reason, /cannot move import binding `sep`/);
});

const lazy = `const top = 1;
function loadPath() { return import("node:path"); }
const loadBelow = async (name) => (await import(\`fs/\${name}\`)).access;
export const seen = [top, typeof loadPath, typeof loadBelow];
export { loadPath, loadBelow };`;

test("move functions that load host modules with import()", async () => {
  const staged = stage(lazy, ["loadPath", "loadBelow"], {
    target: "lib/moved",
    importOrder: ["lib/moved"],
    ...hostOptions(["node:path", "fs/"]),
  });
  const verdict = certifyEquivalence(staged.args);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.match(
    readFileSync(path.join(staged.out, "main/lib/moved.mjs"), "utf8"),
    /import\("node:path"\)[^]*import\(`fs\/\$\{/
  );
  for (const file of [staged.entry, path.join(staged.out, "entry.mjs")]) {
    const { loadPath, loadBelow } = await import(file);
    assert.equal((await loadPath()).basename("/a/b"), "b");
    assert.equal(typeof (await loadBelow("promises")), "function");
  }
});

for (const [name, request, modules] of [
  ["a module that is not listed", '"node:os"', ["node:path"]],
  ["a module below an entry without a final slash", '"fs/promises"', ["fs"]],
  ["a template below an entry without a final slash", "`fs/${name}`", ["fs"]],
  ["a template that starts above the entry", "`f${name}`", ["fs/"]],
  ["a template that reads import.meta", "`fs/${import.meta.url}`", ["fs/"]],
  ["a computed name", "name", ["fs/", "node:path"]],
  ["import options", '"node:path", { with: {} }', ["node:path"]],
]) {
  test(`import() stays in its file with ${name}`, () => {
    const source = `const load = (name) => import(${request});\nexport { load };`;
    const { reason } = certifyEquivalence(stage(source, ["load"], { ...hostOptions(modules) }).args, 1);
    assert.match(reason, /unit 0 uses import\(\) or import\.meta and must stay/);
  });
}

test("import() of a host module does not move past an unknown call", () => {
  const source = 'globalThis.hook?.(); const loaded = import("node:path"); export { loaded };';
  const { reason } = certifyEquivalence(stage(source, ["loaded"], { ...hostOptions(["node:path"]) }).args, 1);
  assert.match(reason, /`loaded`/);
});
