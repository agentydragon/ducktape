import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { runInNewContext } from "node:vm";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const file = path.join(bundle, "chunk-PN7KOLDJ.js");
const editor = parseModule(file);
const units = topLevelStatements(editor);
const init = (ordinal) => units[ordinal].node.declarations[0].init;
const source = ({ start, end }) => editor.sourceText.slice(start, end);

// Execute the production JSX runtime's CommonJS initializer and the complete
// JSX argument of PlusPromoIcon in the same realm as the props literals.
const sites = JSON.parse(execFileSync(process.env.NATIVE_JS, ["first-argument-sites", file], { maxBuffer: 1 << 25 }));
function firstArgument(ordinal) {
  const callEnd = units[ordinal].node.declarations[0].end;
  const matches = sites.filter((s) => s.callEnd === callEnd);
  assert.equal(matches.length, 1);
  return matches[0];
}
const [installRuntime] = init(16).arguments;
const [group] = init(682).arguments;
assert.equal(installRuntime.type, "ArrowFunctionExpression");
assert.equal(group.callee.expressions[1].property.name, "jsxs");
const namespace = group.callee.expressions[1].object.name;

function render(before, after = "") {
  return runInNewContext(`
    const ${namespace} = {};
    (${source(firstArgument(16))})(${namespace});
    const draw = () => (${source(firstArgument(682))});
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
const icons = units.slice(682, 861).map(({ node }) => node.declarations[0].id.name);
const iconInitializers = [677, 678, 679, 680, 681, ...icons.map((_, index) => 682 + index)].map(declaration);

function wholeIcons(advance, ...preloads) {
  const entry = path.join(tmp, "icons.mjs");
  writeFileSync(
    entry,
    [
      ...imports,
      ...[5, 6, 16, 17, 331, 332, 674].map(declaration),
      ...(advance ? [...iconInitializers, initialization] : [initialization, ...iconInitializers]),
      `export const plus = [${icon}.type, ${icon}.props.viewBox, ${icon}.props.className,
        ${icon}.props.children.type, ${icon}.props.children.props.children.length];`,
      `const values = [${icons.join(",")}];
       export const classes = values.map(value => value.props?.className ?? null);
       export const keys = values.map(value => Object.hasOwn(value, "key") ? value.key : null);
       export const memoNames = values.map(value => value.displayName ?? null);`,
    ].join("\n")
  );
  const observed = observeModule(entry, ...preloads);
  assert.equal(observed.error, undefined);
  assert.equal(observed.output, "");
  return observed.exports;
}
const normal = wholeIcons(false);
assert.deepEqual(normal.plus, ["svg", "0 0 24 24", "", "g", 5]);
assert.deepEqual(wholeIcons(true), normal);

// The field helper uses defineProperty when the name already exists. A
// permitted host wrapper can change the prototype during the crossed unit.
function duringShapeCache(name, setup, update) {
  const preload = path.join(tmp, name + ".mjs");
  writeFileSync(
    preload,
    `
    const define = Object.defineProperty;
    define(Function.prototype, "rg", { value: 0, configurable: true });
    ${setup}
    Object.defineProperty = function (target, key, descriptor) {
      if (key === "rg" && typeof target === "function") { ${update} }
      return define(target, key, descriptor);
    };
  `
  );
  const original = wholeIcons(false, preload);
  assert.deepEqual(wholeIcons(true, preload), normal);
  return original;
}
const mirrored = duringShapeCache("mirror", "", 'define(Object.prototype, "mirror", { value: true });');
assert.deepEqual(mirrored.plus, ["svg", "0 0 24 24", "rtl-mirror", "g", 5]);
assert.equal(mirrored.classes.filter((name, index) => name !== normal.classes[index]).length, 158);

// An inherited JSX key changes the element values, including the two SVG
// producers that call JSX directly and the icons with their own mirror option.
const keyed = duringShapeCache("element-key", "", 'define(Object.prototype, "key", { value: "late-key" });');
const hasNewKey = keyed.keys.map((key, index) => key === "late-key" && key !== normal.keys[index]);
assert.equal(hasNewKey.filter(Boolean).length, 162);

// The interop helper calls getOwnPropertyNames on React's exports at unit 331.
// Replacing the writable memo method later changes the 17 memo results.
const memo = duringShapeCache(
  "memo",
  `
    let react;
    const names = Object.getOwnPropertyNames;
    Object.getOwnPropertyNames = function (target) {
      if (Object.hasOwn(target, "memo") && Object.hasOwn(target, "createContext")) react = target;
      return names(target);
    };
  `,
  `
    const original = react.memo;
    react.memo = function (...args) {
      const component = Reflect.apply(original, this, args);
      component.displayName = "late-memo";
      return component;
    };
  `
);
const hasNewName = memo.memoNames.map((name, index) => name === "late-memo" && name !== normal.memoNames[index]);
assert.equal(hasNewName.filter(Boolean).length, 17);
assert.ok(hasNewKey.every((changed, index) => changed !== hasNewName[index]));

// Reuse the input in source order, place the original SVG initializers after
// ShapeCache, and observe the actual emitted entry under all three hosts.
wholeIcons(false);
const entry = path.join(tmp, "icons.mjs");
const operations = path.join(tmp, "phases.json");
const out = path.join(tmp, "phases");
const items = topLevelStatements(parseModule(entry));
const fields = items.findIndex(({ node }) => node.type === "ExpressionStatement");
assert.equal(items[fields].node.expression.expressions[0].arguments[1].value, "rg");
const lastIcon = items.findIndex(({ node }) => node.declarations?.[0].id.name === icons.at(-1));
assert.equal(lastIcon - fields, iconInitializers.length);
const ordinals = (start, end) => Array.from({ length: end - start + 1 }, (_, index) => start + index);
writeFileSync(
  operations,
  JSON.stringify([
    {
      op: "phases",
      source: "icons.mjs",
      phases: [
        { target: "editor_setup.mjs", units: ordinals(imports.length, fields) },
        { target: "icon_elements.mjs", units: ordinals(fields + 1, lastIcon) },
      ],
    },
  ])
);
const run = spawnSync(
  process.env.OPERATIONS,
  ["--placement-only", "--host-promise", "ecmascript", entry, operations, out],
  {
    encoding: "utf8",
  }
);
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);
const emitted = path.join(out, "icons.mjs");
for (const [preloads, expected] of [
  [[], normal],
  [["mirror"], mirrored],
  [["element-key"], keyed],
  [["memo"], memo],
]) {
  assert.deepEqual(observeModule(emitted, ...preloads.map((name) => path.join(tmp, name + ".mjs"))), {
    output: "",
    exports: expected,
  });
}
