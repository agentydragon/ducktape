import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyEquivalence, strictRefusal } from "../../check_move.mjs";
import { moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const entryName = "workers/entry.mjs";

function stage(
  source,
  members,
  {
    target = "lib/moved",
    sourceMatches = [],
    host,
    files = {},
    entryFiles = [],
    fileImports = {},
    entryImports,
    moduleImports = [],
  } = {}
) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "graph-root-"));
  const tree = path.join(root, "tree");
  mkdirSync(path.join(tree, "workers"), { recursive: true });
  writeFileSync(path.join(tree, entryName), source);
  for (const [name, text] of Object.entries(files)) {
    mkdirSync(path.dirname(path.join(tree, name)), { recursive: true });
    writeFileSync(path.join(tree, name), text);
  }
  const fileChunkId = (name) => name.replace(/[^a-zA-Z0-9_-]/g, "_");
  const authored = writePublicationSpec(tree, {
    host,
    chunks: [
      {
        id: "main",
        file: entryName,
        roots: ["main"],
        importOrder: [target],
        imports: entryImports ?? [...entryFiles.map((name) => ({ chunk: fileChunkId(name) })), moduleImport(target)],
      },
      ...Object.keys(files).map((file) => ({
        id: fileChunkId(file),
        file,
        roots: [],
        importOrder: [],
        imports: (fileImports[file] ?? []).map((name) => ({ chunk: fileChunkId(name) })),
      })),
    ],
    modules: [{ root: "main", name: target, members, sourceMatches, imports: moduleImports }],
  });
  return { tree, entry: path.join(tree, entryName), args: authored.args, out: path.join(root, "out") };
}

const reader = `import { shared } from "../shared.mjs";
  const limit = 3;
  function read() { return shared[0] + limit; }
  export const seen = read();`;

test("move code out of an entry that imports a file above its directory", () => {
  const { entry, args, out } = stage(reader, ["limit", "read"], {
    files: { "shared.mjs": "const shared = [7]; export { shared };\n" },
    entryFiles: ["shared.mjs"],
    moduleImports: [{ chunk: "shared_mjs" }],
  });
  const verdict = certifyEquivalence(args(out));
  assert.equal(verdict.entry, entryName);
  assert.deepEqual(verdict.modules.toSorted(), ["shared.mjs", entryName, "workers/main/lib/moved.mjs"]);
  assert.match(readFileSync(path.join(out, entryName), "utf8"), /from "\.\/main\/lib\/moved\.mjs"/);
  for (const file of [entry, path.join(out, entryName)]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { seen: 10 } });
  }
});

test("read an entry's absolute requests below the graph root URL", () => {
  const source = reader.replace("../shared.mjs", "/$app/shared.mjs");
  const { args, out } = stage(source, ["limit", "read"], {
    host: { root_url: "/$app/" },
    files: { "shared.mjs": "const shared = [7]; export { shared };\n" },
    entryFiles: ["shared.mjs"],
    moduleImports: [{ chunk: "shared_mjs" }],
  });
  certifyEquivalence(args(out));
  assert.match(
    readFileSync(path.join(out, "workers/main/lib/moved.mjs"), "utf8"),
    /from "\.\.\/\.\.\/\.\.\/shared\.mjs"/
  );
});

test("refuse an effect moved ahead of a file above the entry's directory", () => {
  const source = 'import "../first.mjs"; globalThis.effect = 1;';
  const { tree, args, out } = stage(source, [], {
    sourceMatches: [{ match: "globalThis.effect = 1;", claim_statement: true }],
    files: { "first.mjs": "globalThis.hook?.();\n" },
    entryFiles: ["first.mjs"],
    entryImports: [moduleImport("lib/moved"), { chunk: "first_mjs" }],
  });
  const verdict = certifyEquivalence(args(out), 1);
  assert.match(verdict.reason, /may change places/);
});

test("keep a dynamic import above the entry's directory and refuse its published path", () => {
  const source = 'const a = 1; function load() { return import("../workers/main/lazy.mjs"); } export { a, load };';
  for (const [target, status] of [
    ["lazy", 1],
    ["workers/lazy", 0],
  ]) {
    const { args, out } = stage(source, ["load"], { target });
    const verdict = certifyEquivalence(args(out), status);
    if (status === 1) assert.match(verdict.reason, /`workers\/main\/lazy\.mjs` is requested by import\(\)/);
  }
});

test("refuse an import that escapes the authored graph root", () => {
  const { args, out } = stage('import "../../outside.mjs"; export const seen = 1;', ["seen"]);
  strictRefusal(args(out));
  assert.equal(existsSync(out), false);
});
