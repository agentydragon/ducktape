import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { certifyEquivalence, certifyMove, hostFlags, strictRefusal } from "../../check_move.mjs";

const name = "workers/entry.mjs";

function stage(source, units, imports, target = "lib/moved.mjs", importOrder = []) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "graph-root-"));
  const tree = path.join(root, "tree");
  mkdirSync(path.join(tree, "workers"), { recursive: true });
  writeFileSync(path.join(tree, name), source);
  writeFileSync(path.join(tree, "shared.mjs"), "const shared = [7]; export { shared };\n");
  const operation = path.join(root, "move.json");
  writeFileSync(
    operation,
    JSON.stringify([{ source: name, target, units, importOrder, imports: { [name]: imports } }])
  );
  return { tree, entry: path.join(tree, name), operation, out: path.join(root, "out") };
}

const reader = `import { shared } from "../shared.mjs";
  const limit = 3;
  function read() { return shared[0] + limit; }
  export const seen = read();`;
const readerImports = ["shared.mjs", "lib/moved.mjs"];

test("move code out of an entry that imports a file above its directory", () => {
  const { tree, entry, operation, out } = stage(reader, [1, 2], readerImports, "lib/moved.mjs", ["shared.mjs"]);
  const verdict = certifyMove(entry, operation, out, ["--graph-root", tree]);
  assert.equal(verdict.entry, name);
  assert.deepEqual(verdict.modules.toSorted(), ["lib/moved.mjs", "shared.mjs", name]);
  assert.match(readFileSync(path.join(out, name), "utf8"), /from "\.\.\/lib\/moved\.mjs"/);
  for (const file of [entry, path.join(out, name)]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { seen: 10 } });
  }
});

test("read an entry's absolute requests below the URL of the graph root", () => {
  const source = reader.replace("../shared.mjs", "/$app/shared.mjs");
  const { tree, entry, operation, out } = stage(source, [1, 2], readerImports, "lib/moved.mjs", ["shared.mjs"]);
  certifyEquivalence(["--graph-root", tree, ...hostFlags({ root_url: "/$app/" }), entry, operation, out]);
  assert.match(readFileSync(path.join(out, "lib/moved.mjs"), "utf8"), /from "\.\.\/shared\.mjs"/);
});

test("refuse an effect moved ahead of a file above the entry's directory", () => {
  const source = 'import "../first.mjs"; globalThis.effect = 1;';
  const { tree, entry, operation, out } = stage(source, [1], ["lib/moved.mjs", "first.mjs"]);
  writeFileSync(path.join(tree, "first.mjs"), "globalThis.hook?.();\n");
  const verdict = certifyEquivalence(["--graph-root", tree, entry, operation, out], 1);
  assert.match(verdict.reason, /may change places/);
});

test("keep a dynamic import above the entry's directory, and refuse a new module at its path", () => {
  const source = 'const a = 1; function load() { return import("../lazy.mjs"); } export { a, load };';
  for (const [target, status] of [
    ["lazy.mjs", 1],
    ["workers/lazy.mjs", 0],
  ]) {
    const { tree, entry, operation, out } = stage(source, [0], [target], target);
    const verdict = certifyEquivalence(["--graph-root", tree, entry, operation, out], status);
    if (status === 1) assert.match(verdict.reason, /`lazy\.mjs` is requested by import\(\)/);
  }
});

for (const [kind, flags] of [
  ["no graph root is given", () => []],
  ["the graph root does not contain the entry", (tree) => ["--graph-root", path.join(tree, "other")]],
]) {
  test(`refuse an import above the entry's directory when ${kind}`, () => {
    const { tree, entry, operation, out } = stage(reader, [1], readerImports);
    mkdirSync(path.join(tree, "other"));
    strictRefusal([...flags(tree), entry, operation, out]);
    assert.equal(existsSync(out), false);
  });
}
