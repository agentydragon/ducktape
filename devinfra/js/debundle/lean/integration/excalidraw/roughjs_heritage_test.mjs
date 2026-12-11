import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { runInNewContext } from "node:vm";
import { dumpParsed } from "../../frontend/annotated_estree.mjs";
import { acorn, eslintScope } from "../../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../../frontend/scope_metadata.mjs";

const chunk = "chunk-X4ON7R5K.js";
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle, "missing Excalidraw production bundle");
const source = path.join(bundle, chunk);
const code = readFileSync(source, "utf8");
assert.equal(
  createHash("sha256").update(code).digest("hex"),
  "385d6b35fb88d57a77c6e3b6e85fbf21cd308fc75ce139da2cf0103f414cba92"
);
const parse = (text) => parseModule(text, acorn.parse, eslintScope);
const units = topLevelStatements(parse(code).ast);
assert.equal(units.length, 73);
for (const [id, name, parent] of [
  [6, "T", undefined],
  [8, "H", "T"],
  [9, "N", "T"],
  [10, "V", undefined],
]) {
  const { id: binding, init } = units[id].node.declarations[0];
  assert.equal(binding.name, name);
  assert.equal(init.type, "ClassExpression");
  assert.equal(init.superClass?.name, parent);
}
const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
const slice = (i) => code.slice(units[i].start, units[i].end);
const parent = slice(6);
const h = slice(8);
const n = slice(9);
const constructorProbe = [
  "const helper = {};",
  "const h = new H(helper);",
  "const n = new N(helper);",
  "if (h.helper !== helper || n.helper !== helper) throw 0;",
  "if (h.renderLines !== H.prototype.renderLines || n._fillPolygons !== N.prototype._fillPolygons) throw 1;",
].join("\n");
const projected = [parent, h, n, constructorProbe].join("\n");
const replaced = [parent, "T = 0;", h, n, constructorProbe].join("\n");

// Node gets hostile ambient properties: neither class creation nor forwarding
// to T's real constructor may touch Object.assign or Math in deferred methods.
const node = (text) =>
  runInNewContext('"use strict";\n' + text, {
    get Object() {
      throw Error("eager Object access");
    },
    get Math() {
      throw Error("eager Math access");
    },
  });
node(projected);
node([parent, slice(10), h, n, constructorProbe].join("\n"));
assert.throws(() => node(replaced), { name: "TypeError" });

// This swap would change a throw during class creation into success: move
// both subclass declarations before T=0, after the original parent allocation.
node([parent, h, n, "T = 0;", constructorProbe].join("\n"));
const replacedClasses = [parent, "T = 0;", h, n].join("\n");
const cases = path.join(process.env.TEST_TMPDIR, "roughjs");
mkdirSync(cases);
const astFile = path.join(cases, "observations.jsonl");
writeFileSync(
  astFile,
  [projected, replaced]
    .map((text) => JSON.stringify(dumpParsed(parse(text), { includeOpaqueCaptures: true })) + "\n")
    .join("")
);
const model = spawnSync(process.env.COREJS, ["--ast", astFile], { encoding: "utf8" });
assert.ifError(model.error);
assert.equal(model.status, 0, model.stderr);
const [ok, bad] = model.stdout.trim().split("\n").map(JSON.parse);
assert.equal(ok.end, "normal", model.stdout);
assert.equal(bad.end, "throw", model.stdout);
assert.equal(bad.region, 3, model.stdout);

const worker = "prefix.mjs";
function move(name, sourcePath, units) {
  const request = path.join(cases, name + ".json");
  const out = path.join(cases, name);
  writeFileSync(request, JSON.stringify([{ source: path.basename(sourcePath), target: worker, units }]));
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", sourcePath, request, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { out, status: result.status, verdict: JSON.parse(result.stdout) };
}

// The pinned placement puts the independent class #10 before the subclasses #8 and #9.
const moved = [0, 1, 2, 3, 4, 5, 6, 7, 10];
const accepted = move("accepted", source, moved);
const { verdict } = accepted;
assert.equal(accepted.status, 0, JSON.stringify(verdict));
assert.equal(verdict.status, "accepted");
assert.equal(verdict.guarantee, "up-to-stop");
assert.equal(verdict.reference.end, "normal");
assert.equal(verdict.reference.units, 72);
assert.deepEqual(verdict.modules.toSorted(), [chunk, worker]);

const emitted = (module) => topLevelStatements(parse(readFileSync(path.join(accepted.out, module), "utf8")).ast);
const entryUnits = emitted(chunk);
const prefixUnits = emitted(worker);
const imports = (statements) =>
  statements.filter(({ node }) => node.type === "ImportDeclaration").map(({ node }) => node.source.value);
assert.deepEqual(imports(entryUnits), ["./prefix.mjs"]);
assert.deepEqual(imports(prefixUnits), []);
const executableOrder = (statements) =>
  statements.flatMap(({ node }) => {
    if (node.type === "ImportDeclaration" || node.type === "ExportNamedDeclaration") return [];
    return [node.declarations?.[0].id.name ?? node.id?.name ?? node.type];
  });
assert.equal(units.at(-1).node.type, "ExportNamedDeclaration");
const originalOrder = executableOrder(units);
assert.equal(originalOrder.length, units.length - 1);
assert.deepEqual(
  executableOrder(prefixUnits),
  moved.map((i) => originalOrder[i])
);
assert.deepEqual(
  executableOrder(entryUnits),
  originalOrder.filter((_, i) => !moved.includes(i))
);

const original = await import(pathToFileURL(source).href);
const split = await import(pathToFileURL(path.join(accepted.out, chunk)).href);
assert.deepEqual(Object.keys(original), ["a", "b", "c"]);
assert.deepEqual(Object.keys(split), Object.keys(original));
function rectangle(api) {
  const generator = api.c.generator();
  assert.equal(Object.getPrototypeOf(generator), api.b.prototype);
  const drawing = generator.rectangle(1, 2, 13, 17, { seed: 123, fill: "#090", fillStyle: "zigzag" });
  assert(drawing.sets.some(({ type }) => type === "fillSketch"));
  assert.equal(Object.getPrototypeOf(drawing.options.randomizer), api.a.prototype);
  return JSON.parse(JSON.stringify(drawing));
}
assert.deepEqual(rectangle(split), rectangle(original));

function refuse(name, text, moved, reason) {
  const input = path.join(cases, name + ".mjs");
  writeFileSync(input, text);
  const result = move(name, input, moved);
  assert.equal(result.status, 1, JSON.stringify(result.verdict));
  assert.equal(result.verdict.status, "rejected");
  assert.equal(result.verdict.refusal?.operation, 1, JSON.stringify(result.verdict));
  assert.match(result.verdict.reason, reason);
  assert.equal(existsSync(result.out), false);
  return result.verdict;
}
const rejected = refuse(
  "direct-write",
  replacedClasses,
  [0, 2, 3],
  /unit 1 would introduce an assignment to imported binding T/
);

// Put the write inside a function that moves with T. The import is legal, but
// calling the function after class creation would still suppress a TypeError.
const replaceParent = "function replaceParent() { T = 0; }";
const indirectWrite = [parent, replaceParent, "replaceParent();", h, n].join("\n");
assert.throws(() => node(indirectWrite), { name: "TypeError" });
node([parent, replaceParent, h, n, "replaceParent();", constructorProbe].join("\n"));
const rejectedOrder = refuse("indirect-write", indirectWrite, [0, 1, 3, 4], /source order|cannot exchange/);
writeFileSync(
  path.join(artifacts, "heritage.json"),
  JSON.stringify({ model: [ok, bad], moved, accepted: verdict, rejected, rejectedOrder }, null, 2) + "\n"
);
