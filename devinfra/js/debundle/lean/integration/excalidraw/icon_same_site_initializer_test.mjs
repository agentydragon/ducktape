import assert from "node:assert/strict";
import { copyFileSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";

const tmp = process.env.TEST_TMPDIR;
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const editor = "chunk-PN7KOLDJ.js";
const program = parseModule(path.join(bundle, editor));
const source = program.sourceText;
const units = topLevelStatements(program).map(({ node }) => node);
const text = ({ start, end }) => source.slice(start, end);
const decl = (ordinal) => units[ordinal].declarations[0];
const printDecl = (ordinal) => `${units[ordinal].kind} ${text(decl(ordinal))};`;
const imports = units.slice(1, 5);
for (const node of imports) {
  assert.equal(node.type, "ImportDeclaration");
  copyFileSync(path.join(bundle, node.source.value), path.join(tmp, node.source.value));
}

const jsx = decl(332).id.name;
const createIcon = decl(679).id.name;
const tablerIconProps = decl(680).id.name;
const plusPromoIcon = decl(682).id.name;
const initializer = decl(682).init;
assert.equal(initializer.callee.name, createIcon);
assert.equal(initializer.arguments[1].name, tablerIconProps);
assert.equal(initializer.arguments[0].callee.expressions[1].object.name, jsx);
assert.equal(units[675].expression.expressions[0].arguments[1].value, "rg");

const icons = "editor/packages/excalidraw/components/icons.mjs";
mkdirSync(path.join(tmp, path.dirname(icons)), { recursive: true });
const clsx = units[2];
const clsxPath = path.posix.relative(path.dirname(icons), clsx.source.value);
const iconImports = [
  text(clsx).replace(clsx.source.raw, JSON.stringify(clsxPath)),
  `import { ${jsx} } from "../../../../jsx-runtime.mjs";`,
];
const iconFactory = [679, 680].map(printDecl);
const write = (file, contents) => writeFileSync(path.join(tmp, file), contents);
write("package.json", '{"type":"module"}');
write("jsx-runtime.mjs", [...imports.map(text), ...[16, 17, 332].map(printDecl), `export { ${jsx} };`].join("\n"));

// The synthetic reader can observe the private var through a native ESM cycle.
write(
  "cyclic-reader.mjs",
  `import { readIcon } from "./${editor}";
   export const early = readIcon();
   export { readIcon as readFromEditor } from "./${editor}";
   console.log("early", typeof early);`
);
const probe = path.join(tmp, "probe.mjs");
writeFileSync(
  probe,
  `export const result = await (async () => {
     try {
       const entry = await import("./${editor}");
       const { early, readFromEditor } = await import("./cyclic-reader.mjs");
       const icon = entry.readIcon();
       return {
         earlyUndefined: early === undefined,
         linkedReader: readFromEditor === entry.readIcon,
         sameIcon: readFromEditor() === icon && entry.readIcon() === icon,
         entryExports: Object.keys(entry),
         svg: [icon.type, icon.props.viewBox, icon.props.className, icon.props.children.type],
         children: icon.props.children.props.children.map(child => child.type),
       };
     } catch (error) {
       if (error === globalThis.iconError) return { error: error.name, sameError: true };
       if (error.name === "TypeError" && error.message.includes("defaultOptions")) {
         return { error: error.name, roughAssignment: true };
       }
       return { unexpected: String(error) };
     }
   })();`
);

function observe(mode, ...preloads) {
  const declaration = text(decl(682));
  const equals = declaration.indexOf("=");
  assert.equal(declaration.slice(0, equals).trim(), plusPromoIcon);
  const makeBody = declaration.slice(equals + 1);
  const helper = "initializePlusPromoIcon";
  const iconSources = [...iconImports, ...iconFactory, `export { ${createIcon}, ${tablerIconProps} };`];
  if (mode === "same-site") iconSources.push(`export const ${helper} = () => (${makeBody});`);
  if (mode === "eager") iconSources.push(`export const ${helper} = (${makeBody});`);
  write(icons, iconSources.join("\n"));

  const fromIcons = mode === "original" ? `${createIcon}, ${tablerIconProps}` : helper;
  const value = mode === "original" ? makeBody : mode === "same-site" ? `${helper}()` : helper;
  write(
    editor,
    [
      ...imports.map(text),
      `import { ${jsx} } from "./jsx-runtime.mjs";`,
      'import "./cyclic-reader.mjs";',
      `import { ${fromIcons} } from "./${icons}";`,
      printDecl(674),
      text(units[675]),
      `${units[682].kind} ${plusPromoIcon} = ${value};`,
      `export function readIcon() { return ${plusPromoIcon}; }`,
      'console.log("editor complete");',
    ].join("\n")
  );
  return observeModule(probe, ...preloads.map((file) => path.join(tmp, file)));
}

const ordinaryIcon = {
  earlyUndefined: true,
  linkedReader: true,
  sameIcon: true,
  entryExports: ["readIcon"],
  svg: ["svg", "0 0 24 24", "", "g"],
  children: ["path", "rect", "line", "path", "path"],
};
const complete = "early undefined\neditor complete\n";
for (const mode of ["original", "same-site", "eager"]) {
  assert.deepEqual(observe(mode), { output: complete, exports: { result: ordinaryIcon } }, mode);
}

write(
  "effect-order.mjs",
  `const define = Object.defineProperty;
   define(Function.prototype, "rg", { value: 0, configurable: true });
   Object.defineProperty = function (target, key, descriptor) {
     if (key === "rg" && typeof target === "function") {
       console.log("ShapeCache");
       define(Object.prototype, "mirror", { get() { console.log("icon options"); return true; } });
     }
     return define(target, key, descriptor);
   };`
);
const mirroredIcon = { ...ordinaryIcon, svg: ["svg", "0 0 24 24", "rtl-mirror", "g"] };
for (const mode of ["original", "same-site"]) {
  assert.deepEqual(observe(mode, "effect-order.mjs"), {
    output: "early undefined\nShapeCache\nicon options\neditor complete\n",
    exports: { result: mirroredIcon },
  });
}
assert.deepEqual(observe("eager", "effect-order.mjs"), {
  output: "early undefined\nShapeCache\neditor complete\n",
  exports: { result: ordinaryIcon },
});

write(
  "icon-throws.mjs",
  `globalThis.iconError = new RangeError("path key");
   Object.defineProperty(Object.prototype, "key", {
     get() {
       console.log(this.stroke, this.d, this.fill);
       throw globalThis.iconError;
     }
   });`
);
write("rough-throws.mjs", 'Object.defineProperty(Object.prototype, "defaultOptions", { value: 0 });');
const iconThrow = {
  output: "early undefined\nnone M0 0h24v24H0z none\n",
  exports: { result: { error: "RangeError", sameError: true } },
};
for (const mode of ["original", "same-site"]) {
  assert.deepEqual(observe(mode, "icon-throws.mjs"), iconThrow);
  assert.deepEqual(observe(mode, "rough-throws.mjs", "icon-throws.mjs"), {
    output: "early undefined\n",
    exports: { result: { error: "TypeError", roughAssignment: true } },
  });
}
assert.deepEqual(observe("eager", "rough-throws.mjs", "icon-throws.mjs"), iconThrow);
