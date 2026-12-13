import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { parse } from "yaml";
import { acorn, eslintScope } from "../../frontend/parser.mjs";
import { readChunkPaths } from "./chunk_paths.mjs";

const read = (file) => readFileSync(file, "utf8");
const files = process.env.EXCALIDRAW_SPEC_FILES.split(" ");
const config = files.find((file) => file.endsWith("/spec/config_template.yaml"));
const chunks = readChunkPaths(process.env.EXCALIDRAW_INPUTS);
const report = JSON.parse(read(process.env.EXCALIDRAW_OPERATIONS_REPORT));
assert.equal(report.mode, "placement-only");
assert.equal(report.status, "accepted");

// Derive requested names and paths directly from the recipe, independently
// of both the resolver's members and its list of applied renames.
const authored = new Map();
for (const [root, chunk] of Object.entries(parse(read(config)).module_roots)) {
  const prefix = path.join(path.dirname(config), "modules", root) + "/";
  for (const file of files.filter((name) => name.startsWith(prefix) && name.endsWith(".yaml"))) {
    const owner = file.slice(prefix.length, -".yaml".length).toLowerCase();
    const target = path.join(path.dirname(chunks.get(chunk)), chunk, owner + ".mjs");
    const names = parse(read(file)).source_matches.flatMap(({ bindings = [] }) =>
      bindings.map((binding) => (typeof binding === "string" ? binding : binding.name))
    );
    assert(!authored.has(target), target);
    authored.set(target, names);
  }
}

function declarations(source) {
  const ast = acorn.parse(source, { sourceType: "module", ecmaVersion: "latest", ranges: true });
  const scopes = eslintScope.analyze(ast, { sourceType: "module", ecmaVersion: 2024 });
  const scope = scopes.scopes.find((s) => s.type === "module");
  return scope.variables.flatMap(({ name, defs }) => defs.filter((d) => d.type !== "ImportBinding").map(() => name));
}

function checkNames(target, names, members, source) {
  assert.deepEqual(Object.values(members).flatMap(Object.values).sort(), names.toSorted(), target);
  const declared = declarations(source);
  for (const name of names) assert.equal(declared.filter((id) => id === name).length, 1, target + ": " + name);
}

assert.deepEqual(report.moves.map(({ target }) => target).sort(), [...authored.keys()].sort());
for (const { target, members } of report.moves) {
  const source = read(path.join(process.env.EXCALIDRAW_OPERATIONS_TREE, target));
  checkNames(target, authored.get(target), members, source);
}

// Both report lists can agree after a deletion. A stale declaration can also
// leave the desired spelling in a string literal or a nested scope.
const names = ["createJotaiStore"];
const correct = "const createJotaiStore = () => 1;";
const members = { 0: { a: names[0] } };
assert.throws(() => checkNames("missing", names, {}, correct), /missing/);
assert.throws(() => checkNames("duplicate", names, { ...members, 1: members[0] }, correct), /duplicate/);
assert.throws(() => checkNames("stale", names, members, 'const a = "createJotaiStore";'), /stale/);
