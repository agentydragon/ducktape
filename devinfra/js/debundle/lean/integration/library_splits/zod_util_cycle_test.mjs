import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";

const util = "v4/core/util.js";
const core = "v4/core/core.js";
const helper = "v4/core/format.mjs";
const dir = realpathSync(process.env.TEST_TMPDIR);
const pkg = path.dirname(createRequire(import.meta.url).resolve("zod/package.json"));
const sha = (bytes) => createHash("sha256").update(bytes).digest("hex");
const source = (name) => readFileSync(path.join(pkg, name), "utf8");
const code = source(util);
assert.equal(sha(code), "bb08133b11b478c8e715038fff26ebea204d7fd5443fba31fe138b142d202efb");
const utilAst = parseModule(path.join(pkg, util));
const units = topLevelStatements(utilAst);
const original = (id, name) => {
  const { node, start, end } = units[id];
  assert.equal(node.declaration.id.name, name);
  return code.slice(start, end);
};
const [mapper, formatter] = [original(8, "joinValues"), original(45, "stringifyPrimitive")];
const firstImport = (text, ast) => {
  const { start, end } = ast.body.find(({ type }) => type === "ImportDeclaration");
  return text.slice(start, end);
};
const utilImport = firstImport(code, utilAst);
const coreImport = firstImport(source(core), parseModule(path.join(pkg, core)));
assert.equal(utilImport, 'import { globalConfig } from "./core.js";');
assert.equal(coreImport, 'import { members as installMembers } from "./util.js";');

const write = (root, route, text) => {
  const file = path.join(root, route);
  mkdirSync(path.dirname(file), { recursive: true });
  writeFileSync(file, text);
  return file;
};
const originalTree = path.join(dir, "source");
write(originalTree, "package.json", '{"type":"module"}\n');
write(
  originalTree,
  util,
  [
    utilImport,
    mapper,
    formatter,
    // These witnesses replace the host-dependent implementations while
    // retaining the original import names and the actual two shipped hoists.
    "export function members() { return globalConfig; }",
    "export const snapshot = globalConfig;",
    "",
  ].join("\n")
);
write(
  originalTree,
  core,
  [coreImport, 'export const globalConfig = "ready";', "export const duringInit = installMembers();", ""].join("\n")
);
// Keep the original hoisted function bodies and the cycle; connect the
// declarations to the same public route with ordinary Node re-exports.
const out = path.join(dir, "out");
cpSync(originalTree, out, { recursive: true });
write(out, helper, [mapper, formatter].join("\n"));
const utilText = readFileSync(path.join(originalTree, util), "utf8");
write(
  out,
  util,
  utilText
    .replace(mapper, 'export { joinValues } from "./format.mjs";')
    .replace(formatter, 'export { stringifyPrimitive } from "./format.mjs";')
);

const observer = `
import * as originalNamespace from "./v4/core/util.js";
import { snapshot, members, joinValues } from "./v4/core/util.js";
import { duringInit } from "./v4/core/core.js";
const repeated = await import("./v4/core/util.js");
if (repeated !== originalNamespace || repeated.joinValues !== joinValues) throw new Error("namespace or export changed");
const receiver = { map(callback) { return { join(sep) { return callback(7) + sep; } }; } };
console.log(JSON.stringify({
  names: Object.keys(repeated), duringInit, current: members(), snapshot, mapped: joinValues(receiver),
}));
`;
const positive = {
  names: ["joinValues", "members", "snapshot", "stringifyPrimitive"],
  duringInit: "ready",
  current: "ready",
  snapshot: "ready",
  mapped: "7|",
};
for (const tree of [originalTree, out]) {
  const observed = execFileSync(process.execPath, ["--input-type=module", "-e", observer], {
    cwd: tree,
    encoding: "utf8",
  });
  assert.deepEqual(JSON.parse(observed), positive);
  // Core as the first root visits util before globalConfig initializes.
  const tdz = spawnSync(process.execPath, [path.join(tree, core)], { encoding: "utf8" });
  assert.equal(tdz.status, 1, tdz.stderr);
  assert.match(tdz.stderr, /ReferenceError: Cannot access 'globalConfig' before initialization/);
}
const edited = path.join(dir, "edited");
cpSync(out, edited, { recursive: true });
const emittedUtil = readFileSync(path.join(out, util), "utf8");
const edge = parseModule(path.join(out, util)).body.find(
  (node) => node.type === "ImportDeclaration" && node.source.value === "./core.js"
);
const [binding] = edge.specifiers;
assert.equal(binding.imported.name, "globalConfig");
assert.equal(emittedUtil.slice(edge.start, edge.end), utilImport);
const wrong = emittedUtil.replace(utilImport, 'import { duringInit as globalConfig } from "./core.js";');
write(edited, util, wrong);
// Both files still exist and the import still resolves, but members now
// reads the cell currently being initialized. The previously good root fails.
const badRun = spawnSync(process.execPath, ["--input-type=module", "-e", observer], {
  cwd: edited,
  encoding: "utf8",
});
assert.equal(badRun.status, 1, badRun.stderr);
assert.match(badRun.stderr, /ReferenceError/);
console.log(JSON.stringify({ source: { ordinals: [8, 45], sha256: sha(code) }, node: positive }));
