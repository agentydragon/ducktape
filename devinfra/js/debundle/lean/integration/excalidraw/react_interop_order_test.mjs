import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { acorn } from "../../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../../frontend/scope_metadata.mjs";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const tmp = process.env.TEST_TMPDIR;

function readChunk(file) {
  const text = readFileSync(path.join(bundle, file), "utf8");
  const { ast } = parseModule(text, acorn.parse);
  const units = topLevelStatements(ast);
  const decl = (ordinal) => units[ordinal].node.declarations[0];
  const emit = (ordinal) => {
    const { start, end } = decl(ordinal);
    return `${units[ordinal].node.kind} ${text.slice(start, end)};`;
  };
  return { ast, decl, emit };
}

function importFor(ast, local) {
  for (const node of ast.body) {
    const spec = node.specifiers?.find((spec) => spec.type === "ImportSpecifier" && spec.local.name === local);
    if (spec) return { imported: spec.imported.name, file: node.source.value };
  }
  assert.fail(`missing import ${local}`);
}

function prepare() {
  const main = readChunk("main.js");
  const app = main.decl(75);
  const dom = main.decl(76);
  const tool = main.decl(77);
  const toESM = app.init.callee.name;
  const react = app.init.arguments[0].callee.name;
  const reactDom = dom.init.arguments[0].callee.name;
  assert.equal(dom.init.callee.name, toESM);
  assert.equal(tool.init.callee.name, toESM);
  assert.equal(tool.init.arguments[0].callee.name, react);
  assert.equal(main.decl(9).id.name, reactDom);

  const jsx = main.decl(79).init.arguments[0].callee.name;
  const runtime = importFor(main.ast, toESM);
  const reactImport = importFor(main.ast, react);
  const editor = readChunk(reactImport.file);
  const reactEntry = editor.decl(6).id.name;
  assert(
    editor.ast.body.some((node) =>
      node.specifiers?.some((spec) => spec.local.name === reactEntry && spec.exported?.name === reactImport.imported)
    )
  );
  const jsxImport = importFor(main.ast, jsx);
  assert.equal(jsxImport.file, reactImport.file);
  assert.equal(main.decl(78).init.arguments[0].callee.name, jsx);
  const jsxEntry = editor.decl(17).id.name;
  assert(
    editor.ast.body.some((node) =>
      node.specifiers?.some((spec) => spec.local.name === jsxEntry && spec.exported?.name === jsxImport.imported)
    )
  );
  const editorCommonJS = editor.decl(5).init.callee.name;
  const mainCommonJS = main.decl(8).init.callee.name;
  const editorWrapper = importFor(editor.ast, editorCommonJS);
  assert.deepEqual(importFor(main.ast, mainCommonJS), editorWrapper);
  assert.equal(editorWrapper.file, runtime.file);

  writeFileSync(path.join(tmp, "package.json"), '{"type":"module"}');
  copyFileSync(path.join(bundle, runtime.file), path.join(tmp, runtime.file));
  writeFileSync(
    path.join(tmp, "providers.mjs"),
    [
      `import { ${runtime.imported} as ${toESM}, ${editorWrapper.imported} as ${editorCommonJS} } from ${JSON.stringify(runtime.file)};`,
      `const ${mainCommonJS} = ${editorCommonJS};`,
      editor.emit(5),
      editor.emit(6),
      `const ${react} = ${reactEntry};`,
      editor.emit(16),
      editor.emit(17),
      `const ${jsx} = ${jsxEntry};`,
      main.emit(8),
      main.emit(9),
      // Earlier bundle units already forced the shared React thunk.
      `${react}();`,
      `export { ${toESM}, ${react}, ${reactDom}, ${jsx} };`,
    ].join("\n")
  );

  // The unchanged esbuild helper reads __esModule on the exports object.
  // The inherited getter leaves the native methods promised by ecmascript alone.
  const preload = path.join(tmp, "module-marker.mjs");
  writeFileSync(
    preload,
    `
let reactCalls = 0;
Object.defineProperty(Object.prototype, "__esModule", {
  configurable: true,
  get() {
    if (Object.hasOwn(this, "createContext")) {
      console.log("React");
      if (++reactCalls === 2) throw new TypeError("second React interop");
    } else if (Object.hasOwn(this, "flushSync")) {
      console.log("React DOM");
      throw new RangeError("React DOM interop");
    }
  },
});
`
  );
  const imports = `import { ${toESM}, ${react}, ${reactDom}, ${jsx} } from "./providers.mjs";`;
  return { main, app, dom, tool, imports, preload };
}

const { main, app, dom, tool, imports, preload } = prepare();

test("advancing ToolButton's React interop ahead of App changes the first exception", () => {
  const source = path.join(tmp, "entry.mjs");
  const candidate = path.join(tmp, "advanced.mjs");
  const toolButton = path.join(tmp, "tool-button.mjs");
  const observations = `export const sameReact = ${app.id.name}.default === ${tool.id.name}.default;
    export const distinctNamespaces = ${app.id.name} !== ${tool.id.name};
    export const canFlush = typeof ${dom.id.name}.flushSync === "function";`;
  writeFileSync(source, [imports, main.emit(75), main.emit(76), main.emit(77), observations].join("\n"));
  writeFileSync(toolButton, [imports, main.emit(77), `export { ${tool.id.name} };`].join("\n"));
  writeFileSync(
    candidate,
    [`import { ${tool.id.name} } from "./tool-button.mjs";`, imports, main.emit(75), main.emit(76), observations].join(
      "\n"
    )
  );

  const normal = { output: "", exports: { canFlush: true, distinctNamespaces: true, sameReact: true } };
  assert.deepEqual(observeModule(source), normal);
  assert.deepEqual(observeModule(candidate), normal);
  assert.deepEqual(observeModule(source, preload), { output: "React\nReact DOM\n", error: "RangeError" });
  assert.deepEqual(observeModule(candidate, preload), { output: "React\nReact\n", error: "TypeError" });

  const request = path.join(tmp, "move.json");
  const out = path.join(tmp, "split");
  writeFileSync(
    request,
    JSON.stringify([
      { source: "entry.mjs", target: "advanced-tool-button.mjs", units: [3], importOrder: ["providers.mjs"] },
    ])
  );
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--host-promise", "ecmascript", source, request, out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).refusal.scheduleFailure?.obligation ?? "", /unit 3 may throw ahead/, run.stdout);
  assert.equal(existsSync(out), false);
});

test("early interop preserves both factory calls until ToolButton crosses the next JSX conversion", () => {
  const component = main.decl(835).id.name;
  const context = main.decl(1534).id.name;
  const report = `console.log(${app.id.name} !== ${tool.id.name}, ${app.id.name}.default === ${tool.id.name}.default,
    typeof ${dom.id.name}.flushSync, ${component}.$$typeof === Symbol.for("react.forward_ref"),
    ${context}._currentValue.container === null, ${context}._currentValue.id === null);`;
  const original = path.join(tmp, "main.mjs");
  const writeEntry = (file, units) => writeFileSync(file, [imports, ...units.map(main.emit), report].join("\n"));
  writeEntry(original, [75, 76, 77, 835, 1534]);

  const request = path.join(tmp, "phases.json");
  writeFileSync(
    request,
    JSON.stringify([
      {
        op: "phases",
        source: "main.mjs",
        phases: [
          { target: "loading_components.mjs", units: [1, 2, 3] },
          { target: "toolbutton.mjs", units: [4] },
          { target: "app.mjs", units: [5] },
        ],
      },
    ])
  );
  const out = path.join(tmp, "five");
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--host-promise", "ecmascript", original, request, out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "toolbutton.mjs"), "utf8"), /\.forwardRef\(/);
  assert.match(readFileSync(path.join(out, "app.mjs"), "utf8"), /\.createContext\(/);

  const host = path.join(tmp, "factory-and-jsx.mjs");
  writeFileSync(
    host,
    `
    let jsxCalls = 0;
    Object.defineProperty(Object.prototype, "__esModule", {
      configurable: true,
      get() {
        if (Object.hasOwn(this, "createContext")) {
          this.forwardRef = () => { throw new TypeError("forwardRef"); };
          this.createContext = () => { throw new RangeError("createContext"); };
        } else if (Object.hasOwn(this, "jsxs") && ++jsxCalls === 2) {
          throw new SyntaxError("second JSX conversion");
        }
      },
    });
  `
  );
  const normal = { output: "true true function true true true\n", exports: {} };
  for (const entry of [original, path.join(out, "main.mjs")]) {
    assert.deepEqual(observeModule(entry), normal);
    assert.deepEqual(observeModule(entry, preload), { output: "React\nReact DOM\n", error: "RangeError" });
    assert.deepEqual(observeModule(entry, host), { output: "", error: "TypeError" });
  }

  // The full candidate keeps ToolButton's JSX conversion (78) before forwardRef,
  // but advances forwardRef past actionDeleteSelected's JSX conversion (79).
  const source = path.join(tmp, "with-jsx.mjs");
  const advanced = path.join(tmp, "advanced-factory.mjs");
  writeEntry(source, [75, 76, 77, 78, 79, 835, 1534]);
  writeEntry(advanced, [75, 76, 77, 78, 835, 79, 1534]);
  assert.deepEqual(observeModule(source), normal);
  assert.deepEqual(observeModule(advanced), normal);
  assert.deepEqual(observeModule(source, host), { output: "", error: "SyntaxError" });
  assert.deepEqual(observeModule(advanced, host), { output: "", error: "TypeError" });
});
