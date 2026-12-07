import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { runInNewContext } from "node:vm";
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

for (const key of ["key", "ref"]) {
  const install = `Object.defineProperty(Object.prototype, "${key}", {
    configurable: true, get() { throw new RangeError("inherited ${key}"); }
  });`;
  // Only the order of icon evaluation and the prototype write changes.
  assert.equal(render("const first = draw();", `${install} first.type`), "g");
  assert.throws(() => render(install, "draw()"), { name: "RangeError", message: `inherited ${key}` });
}
