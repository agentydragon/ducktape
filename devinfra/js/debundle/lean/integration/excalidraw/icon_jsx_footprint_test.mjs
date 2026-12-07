import assert from "node:assert/strict";
import { copyFileSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { runInNewContext } from "node:vm";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { acorn } from "../../translation/parser.mjs";
import { parseModule, topLevelStatements } from "../../translation/scope_metadata.mjs";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const editor = readFileSync(path.join(bundle, "chunk-PN7KOLDJ.js"), "utf8");
const units = topLevelStatements(parseModule(editor, acorn.parse).ast);
const init = (ordinal) => units[ordinal].node.declarations[0].init;
const source = ({ start, end }) => editor.slice(start, end);

// Execute the production JSX runtime's CommonJS initializer and the complete
// JSX argument of PlusPromoIcon in the same realm as the props literals.
const [installRuntime] = init(16).arguments;
const [group] = init(682).arguments;
assert.equal(installRuntime.type, "ArrowFunctionExpression");
assert.equal(group.callee.expressions[1].property.name, "jsxs");
const namespace = group.callee.expressions[1].object.name;

function render(before, after = "") {
  return runInNewContext(`
    const ${namespace} = {};
    (${source(installRuntime)})(${namespace});
    const draw = () => (${source(group)});
    ${before}
    ${after}
  `);
}

const element = render("draw()");
assert.equal(element.type, "g");
assert.equal(element.key, null);
assert.equal(element.ref, null);
assert.deepEqual(
  Array.from(element.props.children, (child) => child.type),
  ["path", "rect", "line", "path", "path"]
);

// React uses membership independently of the value read from props.key.
// Both calls below have a null element key. Only the absent-key path reuses props.
for (const [fields, reused] of [
  ["{}", true],
  ["{ key: undefined }", false],
]) {
  const observed = render(
    `const input = ${fields}; const item = ${namespace}.jsx("g", input);`,
    "[item.key, item.props === input]"
  );
  assert.deepEqual(Array.from(observed), [null, reused]);
}

for (const key of ["key", "ref"]) {
  const install = `Object.defineProperty(Object.prototype, "${key}", {
    configurable: true, get() { throw new RangeError("inherited ${key}"); }
  });`;
  // Only the order of icon evaluation and the prototype write changes.
  assert.equal(render("const first = draw();", `${install} first.type`), "g");
  assert.throws(() => render(install, "draw()"), { name: "RangeError", message: `inherited ${key}` });
}

// Build a slice with the real ESM imports, cached JSX namespace, clsx,
// ShapeCache static fields and complete createIcon call.
const tmp = process.env.TEST_TMPDIR;
const imports = [1, 2, 3, 4].map((index) => {
  const node = units[index].node;
  assert.equal(node.type, "ImportDeclaration");
  copyFileSync(path.join(bundle, node.source.value), path.join(tmp, node.source.value));
  return source(node);
});
const declaration = (index) => `var ${source(units[index].node.declarations[0])};`;
const initialization = source(units[675].node);
assert.equal(units[675].node.expression.expressions[0].arguments[1].value, "rg");
const icon = units[682].node.declarations[0].id.name;
function wholeIcon(advance, ...preloads) {
  const entry = path.join(tmp, "icon.mjs");
  writeFileSync(
    entry,
    [
      ...imports,
      ...[16, 17, 332, 674, 679, 680].map(declaration),
      ...(advance ? [declaration(682), initialization] : [initialization, declaration(682)]),
      `export const result = [${icon}.type, ${icon}.props.viewBox, ${icon}.props.className,
      ${icon}.props.children.type, ${icon}.props.children.props.children.length];`,
    ].join("\n")
  );
  return observeModule(entry, ...preloads);
}
const normal = { output: "", exports: { result: ["svg", "0 0 24 24", "", "g", 5] } };
assert.deepEqual(wholeIcon(false), normal);
assert.deepEqual(wholeIcon(true), normal);

// The field helper uses defineProperty when the name already exists. A
// permitted host wrapper can change the prototype during the crossed unit.
const preload = path.join(tmp, "static-field-host.mjs");
writeFileSync(
  preload,
  `
  const define = Object.defineProperty;
  define(Function.prototype, "rg", { value: 0, configurable: true });
  Object.defineProperty = function (target, key, descriptor) {
    if (key === "rg" && typeof target === "function")
      define(Object.prototype, "mirror", { value: true, configurable: true });
    return define(target, key, descriptor);
  };
`
);
assert.deepEqual(wholeIcon(false, preload).exports.result, ["svg", "0 0 24 24", "rtl-mirror", "g", 5]);
assert.deepEqual(wholeIcon(true, preload), normal);
