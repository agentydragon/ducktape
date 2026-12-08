import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { acorn, eslintScope } from "../../translation/parser.mjs";
import { parseModule, topLevelStatements } from "../../translation/scope_metadata.mjs";
import { walk } from "../../translation/syntax_inventory.mjs";

const chunk = "chunk-PN7KOLDJ.js";
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle);
const original = path.join(bundle, chunk);
const sha256 = (bytes) => createHash("sha256").update(bytes).digest("hex");
const code = readFileSync(original, "utf8");
const hashes = JSON.parse(readFileSync(new URL("./main_static_sha256.json", import.meta.url), "utf8"));
const originalHash = sha256(code);
assert.equal(originalHash, hashes[chunk]);

const parse = (source) => parseModule(source, acorn.parse, eslintScope);
const parsed = parse(code);
const units = topLevelStatements(parsed.ast);
assert.equal(units.length, 1787);
const moduleScope = parsed.scopes.scopes.find(({ type }) => type === "module");
const ordinal = ({ start, end }) => {
  const i = units.findIndex((u) => u.start <= start && end <= u.end);
  assert(i >= 0);
  return i;
};
const deps = units.map(() => new Set());
for (const variable of moduleScope.variables) {
  const definitions = new Set(variable.identifiers.map(ordinal));
  for (const ref of variable.references) {
    if (ref.isWrite() && ref.from.variableScope === moduleScope) definitions.add(ordinal(ref.identifier));
  }
  for (const ref of variable.references) {
    if (ref.isRead()) for (const i of definitions) deps[ordinal(ref.identifier)].add(i);
  }
}
function closure(seed) {
  const ids = new Set(seed);
  for (const i of ids) for (const dependency of deps[i]) ids.add(dependency);
  return [...ids].sort((a, b) => a - b);
}

assert(deps[1338].has(1337));
assert(deps[1338].has(1745));
assert(deps[1745].has(1699));
const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
const wholeScroll = closure([1337, 1338]);
assert.deepEqual(
  wholeScroll.filter((i) => units[i].node.type === "ImportDeclaration"),
  [0, 1, 3, 4]
);

const moved = [616, 617, 618, 621];
const consumer = 1745;
const executable = closure([consumer]);
assert.deepEqual(executable, [...moved, 1699, consumer]);
const exportId = 1786;
const row = units[exportId].node;
assert.equal(row.type, "ExportNamedDeclaration");
assert.equal(row.source, null);
const publication = row.specifiers.filter(({ local }) =>
  moduleScope.set.get(local.name).identifiers.some((id) => executable.includes(ordinal(id)))
);
assert.deepEqual(
  publication.map(({ local, exported }) => [local.name, exported.name]),
  [
    ["ye", "hc"],
    ["gs", "kc"],
    ["Vc", "zj"],
  ]
);
const aliasText = "export { " + publication.map(({ start, end }) => code.slice(start, end)).join(", ") + " };\n";
const ids = [...executable, exportId];
const entry = "entry.mjs";
const helper = "packages/excalidraw/element/typechecks.mjs";
const rowText = (i) => {
  const { node, start, end } = units[i];
  assert.equal(node.type, "VariableDeclaration");
  assert.equal(node.kind, "var");
  assert.equal(node.declarations.length, 1);
  assert.equal(node.declarations[0].init.type, "ArrowFunctionExpression");
  // Restore the shared var keyword for each comma-list declarator. The
  // identifier and initializer bytes themselves are copied from the editor.
  const text = code.slice(start, end);
  return (text.startsWith("var ") ? text : "var " + text).replace(/;?$/, ";");
};
const statements = (group) => group.map(rowText).join("\n") + "\n";
const flatCode = statements(executable) + aliasText;
assert.equal(sha256(flatCode), "3653cc7b60e31948d0945861863790696164a9b12348e7fb2d744900cfa4877e");
const flat = path.join(artifacts, "visible-elements.mjs");
writeFileSync(flat, flatCode);
const projected = parse(flatCode);
assert.equal(topLevelStatements(projected.ast).length, ids.length);
assert.deepEqual(projected.scopes.globalScope.through, []);
walk(projected.ast, (node) => {
  assert(!["ImportDeclaration", "ImportExpression", "MetaProperty"].includes(node.type));
});

// Append the observer to a separate copy to call the private getVisibleElements.
const observer = `
const visibleElementsInputs = [
  { id:"deleted", type:"rectangle", width:4, height:3, isDeleted:true },
  { id:"zero", type:"rectangle", width:0, height:0 },
  { id:"box", type:"rectangle", width:4, height:3 },
  { id:"short-line", type:"line", width:5, height:0, points:[[0,0]] },
  { id:"line", type:"line", width:5, height:0, points:[[0,0],[5,0]] },
  { id:"short-freedraw", type:"freedraw", width:5, height:0, points:[[0,0]] },
  { id:"freedraw", type:"freedraw", width:5, height:0, points:[[0,0],[5,0]] }
];
const visibleElementsActual = Lm(visibleElementsInputs);
function exerciseSuppliedFilter(fails) {
  const sentinel = {};
  const first = fails ? {
    ...visibleElementsInputs[5],
    get isDeleted() { throw sentinel; },
  } : visibleElementsInputs[5];
  const second = visibleElementsInputs[2];
  const receiver = {
    trace: 0,
    filter(callback) {
      if (this !== receiver) throw new Error("lost receiver");
      this.trace = 1;
      const firstDecision = callback(first);
      this.firstDecision = firstDecision;
      this.trace = 12;
      const secondDecision = callback(second);
      const result = [];
      if (firstDecision) result.push(first);
      if (secondDecision) result.push(second);
      return result;
    },
  };
  try {
    const result = Lm(receiver);
    if (result === receiver || result.at(-1) !== second) throw new Error("wrong result reference");
    return { trace: receiver.trace, selected: result.length, threw: false };
  } catch (error) {
    if (error !== sentinel) throw error;
    if ("firstDecision" in receiver) throw new Error("callback completed before throw");
    return { trace: receiver.trace, selected: 0, threw: true };
  }
}
console.log(JSON.stringify({
  ids:visibleElementsActual.map(e=>e.id),
  sameObjects:visibleElementsActual.every(e=>visibleElementsInputs.includes(e)),
  freshArray:visibleElementsActual !== visibleElementsInputs,
  linear:ye(visibleElementsInputs[3]),
  smallFreedraw:Vc(visibleElementsInputs[5]),
  suppliedFilter: [exerciseSuppliedFilter(false), exerciseSuppliedFilter(true)],
}));
`;
function observe(file) {
  const observed = path.join(path.dirname(file), "observe.mjs");
  writeFileSync(observed, readFileSync(file, "utf8") + "\n" + observer);
  try {
    return JSON.parse(execFileSync(process.execPath, [observed], { encoding: "utf8" }));
  } finally {
    rmSync(observed);
  }
}
function layout(name, importSt) {
  const dir = path.join(artifacts, name);
  const owner = path.join(dir, helper);
  mkdirSync(path.dirname(owner), { recursive: true });
  writeFileSync(owner, statements(moved) + "export { st, ye, gs };\n");
  const main = path.join(dir, entry);
  writeFileSync(
    main,
    "import { " + importSt + ', ye, gs } from "./' + helper + '";\n' + statements([1699, consumer]) + aliasText
  );
  return main;
}
const expected = {
  ids: ["box", "line", "freedraw"],
  sameObjects: true,
  freshArray: true,
  linear: true,
  smallFreedraw: true,
  suppliedFilter: [
    { trace: 12, selected: 1, threw: false },
    { trace: 1, selected: 0, threw: true },
  ],
};
assert.deepEqual(observe(flat), expected);
const handWired = observe(layout("reference-layout", "st"));
assert.deepEqual(handWired, expected);
// Rewire only the private import to a different original function. gs
// expects a type string; the original st expects an element object.
const wrong = observe(layout("wrong-cell", "gs as st"));
assert.deepEqual(wrong, {
  ...expected,
  ids: ["box", "line", "short-freedraw", "freedraw"],
  smallFreedraw: false,
  suppliedFilter: [{ ...expected.suppliedFilter[0], selected: 2 }, expected.suppliedFilter[1]],
});
