import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { cpSync, copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { placement } from "../../check_move.mjs";
import { chunkImport, moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/dynamic_import");
const tmp = process.env.TEST_TMPDIR;

const probe = `
const entry = await import(process.argv[1]);
const lazy = await entry.load();
const first = lazy.view();
entry.bump();
const second = lazy.view();
console.log(JSON.stringify({
  here: entry.here,
  limit: entry.limit,
  counters: [first.counter, second.counter, entry.counter],
  sameTable: second.table === entry.table,
  sameBump: second.bump === entry.bump,
  sameNamespace: (await entry.loadNamed("./lazy.mjs")) === lazy,
  described: await entry.describe("x"),
  missing: await entry.loadNamed("./missing.mjs").then(() => "loaded", (error) => error.code),
}));
`;

function observe(tree) {
  return execFileSync(
    process.execPath,
    ["--input-type=module", "-e", probe, pathToFileURL(path.join(tree, "entry.mjs"))],
    { encoding: "utf8" }
  );
}

function input() {
  const root = mkdtempSync(path.join(tmp, "dynamic-import-"));
  cpSync(fixture, root, { recursive: true, dereference: true });
  return root;
}

function spec(root, moved, { collision = false } = {}) {
  if (collision) {
    const entry = path.join(root, "entry.mjs");
    writeFileSync(entry, readFileSync(entry, "utf8").replaceAll("./lazy.mjs", "./main/lazy.mjs"));
  }
  const movedNames = moved.map(({ name }) => name);
  const chunks = [
    {
      id: "main",
      file: "entry.mjs",
      roots: [],
      importOrder: movedNames,
      imports: [chunkImport("shared"), ...movedNames.map(moduleImport)],
    },
    { id: "shared", file: "shared.mjs", roots: [], importOrder: [], imports: [] },
  ];
  const modules = moved.map(({ name, members, imports = [] }) => ({ name, members, imports }));
  if (collision) {
    modules.push({ name: "lazy", members: ["table"], imports: [] });
    chunks[0].importOrder.push("lazy");
    chunks[0].imports.push(moduleImport("lazy"));
  }
  return writePublicationSpec(root, { chunks, modules });
}

test("move selected declarations around pinned import() and import.meta units; the lazy module sees live bindings", () => {
  const root = input();
  const authored = spec(root, [
    { name: "state", members: ["counter", "bump"] },
    { name: "table", members: ["table"] },
  ]);
  const out = path.join(tmp, "dynamic-import-out");
  const result = placement(["--placement-only", ...authored.args(out)]);
  assert.deepEqual(result.modules.toSorted(), ["entry.mjs", "main/state.mjs", "main/table.mjs", "shared.mjs"]);
  assert.equal(existsSync(path.join(out, "lazy.mjs")), false);
  copyFileSync(path.join(fixture, "lazy.mjs"), path.join(out, "lazy.mjs"));
  const original = observe(fixture);
  assert.equal(
    original,
    "entry hello 3 entry.mjs 9\nlazy 0\n" +
      JSON.stringify({
        here: "entry.mjs",
        limit: 9,
        counters: [0, 1, 1],
        sameTable: true,
        sameBump: true,
        sameNamespace: true,
        described: "3:1:x",
        missing: "ERR_MODULE_NOT_FOUND",
      }) +
      "\n"
  );
  assert.equal(observe(out), original);
});

test("move both dynamic loaders into another directory while preserving their requests", () => {
  const root = input();
  const authored = spec(root, [
    { name: "state", members: ["counter", "bump"] },
    { name: "table", members: ["table"] },
    { name: "loaders/load", members: ["load", "describe"] },
  ]);
  const out = path.join(tmp, "dynamic-import-loaders-out");
  const result = placement(["--placement-only", ...authored.args(out)]);
  assert.deepEqual(result.modules.toSorted(), [
    "entry.mjs",
    "main/loaders/load.mjs",
    "main/state.mjs",
    "main/table.mjs",
    "shared.mjs",
  ]);
  const loaders = readFileSync(path.join(out, "main/loaders/load.mjs"), "utf8");
  assert.equal(loaders.match(/import\("\.\.\/\.\.\/lazy\.mjs"\)/g)?.length, 2, loaders);
  assert.doesNotMatch(loaders, /"\.\/lazy\.mjs"/);
  copyFileSync(path.join(fixture, "lazy.mjs"), path.join(out, "lazy.mjs"));
  assert.equal(observe(out), observe(root));
});

for (const [name, members, moveName] of [
  ["computed loader", ["loadNamed"], "computed"],
  ["import.meta.url reader", ["here"], "metadata"],
]) {
  test(`refuse the ${name} before publication`, () => {
    const root = input();
    const authored = spec(root, [{ name: moveName, members }]);
    const out = path.join(tmp, `refused-${moveName}`);
    const result = placement(["--placement-only", ...authored.args(out)], 1);
    assert.match(result.reason, /uses import\(\) or import\.meta and must stay/);
    assert.equal(existsSync(out), false);
  });
}

test("refuse an authored module at the existing lazy target", () => {
  const root = input();
  const authored = spec(root, [], { collision: true });
  const out = path.join(tmp, "refused-lazy-target");
  const result = placement(["--placement-only", ...authored.args(out)], 1);
  assert.match(result.reason, /`main\/lazy.mjs` is requested by import\(\)/);
  assert.equal(existsSync(out), false);
});
