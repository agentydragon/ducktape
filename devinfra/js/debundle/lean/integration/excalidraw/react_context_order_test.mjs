import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const tmp = process.env.TEST_TMPDIR;

function readChunk(file) {
  const input = path.join(bundle, file);
  const ast = parseModule(input);
  const text = ast.sourceText;
  const sites = JSON.parse(execFileSync(process.env.NATIVE_JS, ["initializer-sites", input]));
  function initializer(name, outer) {
    const matches = sites.filter((s) => s.name === name && outer.start <= s.start && s.stop <= outer.end);
    assert.equal(matches.length, 1, name);
    const [{ start, rhs, stop }] = matches;
    return { declaration: text.slice(start, stop), value: text.slice(rhs, stop) };
  }
  const units = topLevelStatements(ast);
  const decl = (ordinal) => units[ordinal].node.declarations[0];
  const source = ({ start, end }) => text.slice(start, end);
  const emitDecl = (ordinal) => `${units[ordinal].node.kind} ${source(decl(ordinal))};`;
  return { ast, text, decl, source, emitDecl, initializer };
}

function importedBinding(chunk, name) {
  for (const node of chunk.ast.body) {
    const found = node.specifiers?.find((spec) => spec.type === "ImportSpecifier" && spec.local.name === name);
    if (found) return { imported: found.imported.name, file: node.source.value };
  }
  assert.fail(`missing import ${name}`);
}

const main = readChunk("main.js");
const app = main.decl(75);
const primitive = main.decl(109);
const keys = main.decl(122);
const reduce = main.decl(123);
const context = main.decl(1529);
const toESM = importedBinding(main, app.init.callee.name);
const reactLocal = app.init.arguments[0].callee.name;
const reactImport = importedBinding(main, reactLocal);
const editor = readChunk(reactImport.file);
const createCommonJS = importedBinding(editor, editor.decl(5).init.callee.name);
const reactIndex = editor.decl(6).id.name;
assert(
  editor.ast.body.some((node) =>
    node.specifiers?.some((spec) => spec.local.name === reactIndex && spec.exported?.name === reactImport.imported)
  )
);
assert.equal(toESM.file, createCommonJS.file);
assert.equal(reduce.init.callee.object.name, keys.id.name);
assert.equal(reduce.init.callee.property.name, "reduce");
assert.equal(context.init.callee.object.object.name, app.id.name);
assert.equal(context.init.callee.object.property.name, "default");
assert.equal(context.init.callee.property.name, "createContext");
assert.equal(context.init.arguments[0].value, null);

// Keep the pinned CommonJS initialization, interop helper, and crossed callback.
// The namespace module supplies all bindings that the two eager calls share.
writeFileSync(path.join(tmp, "package.json"), '{"type":"module"}');
writeFileSync(path.join(tmp, toESM.file), readChunk(toESM.file).text);
writeFileSync(
  path.join(tmp, "namespace.mjs"),
  [
    `import { ${toESM.imported} as ${app.init.callee.name}, ${createCommonJS.imported} as ${editor.decl(5).init.callee.name} } from ${JSON.stringify(toESM.file)};`,
    editor.emitDecl(5),
    editor.emitDecl(6),
    `const ${reactLocal} = ${reactIndex};`,
    main.emitDecl(75),
    main.emitDecl(77),
    main.emitDecl(109),
    main.emitDecl(122),
    `export { ${app.id.name}, ${main.decl(77).id.name}, ${primitive.id.name}, ${keys.id.name} };`,
  ].join("\n")
);

const host = path.join(tmp, "replaced-factory.mjs");
writeFileSync(
  host,
  `
const names = Object.getOwnPropertyNames;
const reduce = Array.prototype.reduce;
let react;
Object.getOwnPropertyNames = function (value) {
  if (value?.version === "19.3.0" && Object.hasOwn(value, "createContext")) react = value;
  return names(value);
};
Array.prototype.reduce = function (callback, initial) {
  if (this.length === 16 && this[0] === "a" && this[15] === "ul") {
    if (!react) throw new TypeError("the interop helper did not expose React");
    react.createContext = () => { throw new RangeError("replaced createContext"); };
    console.log("replaced factory");
  }
  return reduce.call(this, callback, initial);
};
`
);

const prototype = path.join(tmp, "inherited-setters.mjs");
writeFileSync(
  prototype,
  `
for (const key of ["Provider", "Consumer"]) {
  Object.defineProperty(Object.prototype, key, {
    configurable: true, set() { throw new RangeError("inherited setter"); },
  });
}
`
);

const header = `import { ${app.id.name}, ${primitive.id.name}, ${keys.id.name} } from "./namespace.mjs";`;
const factory = main.initializer(context.id.name, context).value;
const name = context.id.name;
const source = main.emitDecl(1529);
const crossed = main.emitDecl(123);
const report = `
const binding = Object.getOwnPropertyDescriptor(${app.id.name}, "default");
console.log("namespace", binding.value === ${primitive.id.name}.default,
  !binding.writable, !binding.configurable, Object.getOwnPropertyDescriptor(binding.value, "createContext").writable);
console.log("context", ${name}.Provider === ${name}, ${name}.Consumer._context === ${name},
  ${name}.$$typeof === Symbol.for("react.context"), ${name}.Consumer.$$typeof === Symbol.for("react.consumer"),
  ${name}._currentValue === null, ${name}._currentValue2 === null, ${name}._threadCount);
`;
const entry = path.join(tmp, "entry.mjs");
const normal = { output: "namespace true true true true\ncontext true true true true true true 0\n", exports: {} };
const replaced = { output: "replaced factory\n", error: "RangeError" };

function factoryBody() {
  const initializer = editor.decl(5).init.arguments[0].body.body;
  const assignments = initializer
    .filter(({ type }) => type === "ExpressionStatement")
    .flatMap(({ expression }) => (expression.type === "SequenceExpression" ? expression.expressions : [expression]));
  const installed = assignments.find(
    ({ type, left }) => type === "AssignmentExpression" && left.property?.name === "createContext"
  );
  const [record, provider, consumer] = installed.right.body.body[0].argument.expressions;
  assert.equal(provider.left.property.name, "Provider");
  assert.equal(consumer.left.property.name, "Consumer");
  const bindings = initializer
    .filter(({ type }) => type === "VariableDeclaration")
    .flatMap(({ declarations }) => declarations);
  const tags = [record.right, consumer.right].map(({ properties }) => {
    const field = properties.find(({ key }) => key.name === "$$typeof");
    return bindings.find(({ id }) => id.name === field.value.name);
  });
  assert.deepEqual(
    tags.map(({ init }) => init.arguments[0].value),
    ["react.context", "react.consumer"]
  );
  return [
    ...tags.map((tag) => `var ${editor.initializer(tag.id.name, editor.decl(5)).declaration};`),
    `const make = ${editor.source(installed.right)};`,
  ].join("\n");
}

function split(label, unit, input = entry) {
  const operations = path.join(tmp, `${label}.json`);
  const out = path.join(tmp, label);
  writeFileSync(
    operations,
    JSON.stringify([
      { source: path.basename(input), target: "context.mjs", units: [unit], importOrder: ["namespace.mjs"] },
    ])
  );
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--host-promise", "ecmascript", input, operations, out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  return { run, verdict: JSON.parse(run.stdout), out };
}

test("the pinned factory installs two own links with the captured React tags", () => {
  writeFileSync(entry, [header, crossed, source, report].join("\n"));
  assert.deepEqual(observeModule(entry), normal);
  assert.deepEqual(observeModule(entry, prototype), normal);
  const advanced = path.join(tmp, "advanced.mjs");
  writeFileSync(advanced, [header, source, crossed, report].join("\n"));
  assert.deepEqual(observeModule(advanced), normal);
  assert.deepEqual(observeModule(entry, host), replaced);
  assert.deepEqual(observeModule(advanced, host), { ...normal, output: `replaced factory\n${normal.output}` });
  const rejected = split("rejected", 2);
  assert.equal(rejected.run.status, 1, rejected.run.stdout + rejected.run.stderr);
  assert.match(rejected.verdict.refusal.scheduleFailure.obligation, /may throw ahead/);
  assert.equal(existsSync(rejected.out), false);
});

test("moving the text editor's context before ToolButton can change the first exception", () => {
  const toolReact = main.decl(77).id.name;
  const tool = main.decl(835);
  const container = main.decl(1534);
  assert.equal(tool.init.callee.object.object.name, toolReact);
  assert.equal(tool.init.callee.property.name, "forwardRef");
  assert.equal(container.init.callee.object.object.name, app.id.name);
  assert.equal(container.init.callee.property.name, "createContext");
  const imports = `import { ${toolReact}, ${app.id.name} } from "./namespace.mjs";`;
  const inspect = `console.log(${tool.id.name}.$$typeof === Symbol.for("react.forward_ref"),
    ${container.id.name}._currentValue.container === null, ${container.id.name}._currentValue.id === null);`;
  const normal = { output: "true true true\n", exports: {} };
  const original = path.join(tmp, "tool-then-context.mjs");
  const advanced = path.join(tmp, "context-then-tool.mjs");
  writeFileSync(original, [imports, main.emitDecl(835), main.emitDecl(1534), inspect].join("\n"));
  writeFileSync(advanced, [imports, main.emitDecl(1534), main.emitDecl(835), inspect].join("\n"));

  // esbuild reads __esModule on the CommonJS exports object. An inherited
  // getter can see React before either initializer runs.
  const preload = path.join(tmp, "observe-react-factories.mjs");
  writeFileSync(
    preload,
    `
    Object.defineProperty(Object.prototype, "__esModule", {
      configurable: true,
      get() {
        if (Object.hasOwn(this, "forwardRef") && Object.hasOwn(this, "createContext")) {
          this.forwardRef = () => { throw new TypeError("forwardRef"); };
          this.createContext = () => { throw new RangeError("createContext"); };
        }
        return undefined;
      }
    });
  `
  );
  assert.deepEqual(observeModule(original), normal);
  assert.deepEqual(observeModule(advanced), normal);
  assert.deepEqual(observeModule(original, preload), { output: "", error: "TypeError" });
  assert.deepEqual(observeModule(advanced, preload), { output: "", error: "RangeError" });
  const rejected = split("advance-container", 2, original);
  assert.equal(rejected.run.status, 1, rejected.run.stdout + rejected.run.stderr);
  assert.equal(rejected.verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
});

test("startup phases extract the original context initializer after the reducer", () => {
  writeFileSync(entry, [header, crossed, source, report].join("\n"));
  const operations = path.join(tmp, "phases.json");
  const out = path.join(tmp, "phases");
  writeFileSync(
    operations,
    JSON.stringify([
      {
        op: "phases",
        source: "entry.mjs",
        phases: [
          { target: "primitive.mjs", units: [1] },
          { target: "context.mjs", units: [2] },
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
  const emitted = path.join(out, "entry.mjs");
  assert.match(readFileSync(path.join(out, "context.mjs"), "utf8"), /\.createContext\(null\)/);
  assert.deepEqual(observeModule(emitted), normal);
  assert.deepEqual(observeModule(emitted, prototype), normal);
  assert.deepEqual(observeModule(emitted, host), replaced);
});

test("Operations can move a wrapper definition and keep the live call after the reducer", () => {
  writeFileSync(
    entry,
    [
      header,
      `function makeAppContext() { return ${factory}; }`,
      crossed,
      `var ${name} = makeAppContext();`,
      report,
    ].join("\n")
  );
  const moved = split("wrapper", 1);
  assert.equal(moved.run.status, 0, moved.run.stdout + moved.run.stderr);
  assert.deepEqual(moved.verdict.modules.toSorted(), [
    path.basename(toESM.file),
    "context.mjs",
    "entry.mjs",
    "namespace.mjs",
  ]);
  const emitted = path.join(moved.out, "entry.mjs");
  for (const [preloads, result] of [
    [[], normal],
    [[prototype], normal],
    [[host], replaced],
  ]) {
    assert.deepEqual(observeModule(entry, ...preloads), result);
    assert.deepEqual(observeModule(emitted, ...preloads), result);
  }
});

test("CoreJS runs the pinned factory body and its two captured symbol initializers", () => {
  const input = path.join(tmp, "factory-body.mjs");
  const operations = path.join(tmp, "identity.json");
  writeFileSync(operations, JSON.stringify([{ source: "factory-body.mjs", target: "tag.mjs", units: [0] }]));
  const body = factoryBody();
  for (const [comparison, ending] of [
    ["===", "normal"],
    ["!==", "threw"],
  ]) {
    writeFileSync(
      input,
      `${body}
const first = make(null);
const second = make(null);
if (first ${comparison} second || first.Consumer === second.Consumer ||
    first.Provider !== first || first.Consumer._context !== first ||
    first.$$typeof !== Symbol.for("react.context") || first.Consumer.$$typeof !== Symbol.for("react.consumer") ||
    first._currentValue !== null || first._currentValue2 !== null || first._threadCount !== 0) {
  throw "incorrect context";
}`
    );
    const run = spawnSync(
      process.env.OPERATIONS,
      ["--placement-only", "--host-promise", "ecmascript", input, operations, path.join(tmp, `factory-body-${ending}`)],
      { encoding: "utf8" }
    );
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    assert.equal(verdict.reference.end, ending, run.stdout);
    if (ending === "normal") assert.deepEqual(observeModule(input, prototype), { output: "", exports: {} });
  }
});
