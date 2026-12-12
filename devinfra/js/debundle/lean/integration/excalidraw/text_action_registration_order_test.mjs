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
  const source = readFileSync(path.join(bundle, file), "utf8");
  const nodes = topLevelStatements(parseModule(source, acorn.parse).ast).map(({ node }) => node);
  const slice = ({ start, end }) => source.slice(start, end);
  const declaration = (ordinal) => nodes[ordinal].declarations[0];
  const binding = (ordinal) => declaration(ordinal).id.name;
  const emit = (ordinal) => `${nodes[ordinal].kind} ${slice(declaration(ordinal))};`;
  return { nodes, slice, declaration, binding, emit };
}

test("font-size and zoom actions must keep their positions in the pinned action registry", () => {
  const main = readChunk("main.js");
  const editor = readChunk("chunk-PN7KOLDJ.js");
  const write = (file, lines) => {
    const target = path.join(tmp, file);
    writeFileSync(target, lines.join("\n") + "\n");
    return target;
  };
  write("package.json", ['{"type":"module"}']);

  // Use the shipped esbuild runtime, React JSX factory, clsx and original action icons.
  const iconImports = [editor.nodes[2], editor.nodes[4]];
  for (const {
    source: { value: file },
  } of iconImports)
    copyFileSync(path.join(bundle, file), path.join(tmp, file));
  const iconBindings = [
    [839, 707],
    [948, 797],
    [964, 704],
    [965, 705],
    [966, 706],
  ].map(([action, icon]) => {
    const property = main.declaration(action).init.arguments[0].properties.find(({ key }) => key.name === "icon");
    return { local: editor.binding(icon), imported: property.value.name };
  });
  write("icons.mjs", [
    ...iconImports.map(editor.slice),
    ...[16, 17, 332, 679, 680, 681, 704, 705, 706, 707, 797].map(editor.emit),
    `export { ${iconBindings.map(({ local, imported }) => `${local} as ${imported}`).join(", ")} };`,
  ]);

  const register = main.declaration(839).init.callee.name;
  write("register.mjs", [
    ...[1415, 1416].map(editor.emit),
    `export { ${editor.binding(1415)} as actions, ${editor.binding(1416)} as ${register} };`,
  ]);
  const imports = [
    `import { actions, ${register} } from "./register.mjs";`,
    `import { ${iconBindings.map(({ imported }) => imported).join(", ")} } from "./icons.mjs";`,
  ];
  const report = "export const actionNames = actions.map(({ name }) => name);";
  // The delete and auto-resize registrations bracket both text editor providers in main.
  const actions = {
    actionDeleteSelected: [839],
    actionProperties: [948, 949],
    actionCanvas: [964, 965, 966],
    actionTextAutoResize: [1522],
  };
  const sourceUnits = Object.values(actions).flat();
  const original = write("source.mjs", [...imports, ...sourceUnits.map(main.emit), report]);
  for (const [owner, units] of Object.entries(actions)) write(`${owner}.mjs`, [...imports, ...units.map(main.emit)]);

  const checkPhases = (label, owners) => {
    const phases = owners.map((owner) => ({
      target: `${owner}.mjs`,
      units: actions[owner].map((ordinal) => imports.length + sourceUnits.indexOf(ordinal)),
    }));
    const operations = write(`${label}.json`, [JSON.stringify([{ op: "phases", source: "source.mjs", phases }])]);
    const out = path.join(tmp, label);
    const run = spawnSync(
      process.env.OPERATIONS,
      [
        // Check the placement with all providers lowered. The native replay below exercises startup.
        "--placement-only",
        "--lower-all",
        "--host-promise",
        "ecmascript",
        "--host-promise",
        "import-meta-absent-env",
        "--host-promise",
        "window-startup",
        original,
        operations,
        out,
      ],
      { encoding: "utf8" }
    );
    assert.ifError(run.error);
    return { run, out, verdict: JSON.parse(run.stdout) };
  };
  const observe = (label, order) => {
    const requests = order.map((owner) => `import "./${owner}.mjs";`);
    return observeModule(write(`${label}.mjs`, [...imports, ...requests, report]));
  };
  const textProviders = ["actionProperties", "actionCanvas"];
  const fontAndZoom = ["decreaseFontSize", "increaseFontSize", "zoomIn", "zoomOut", "resetZoom"];
  const recorded = (actionNames) => ({ output: "", exports: { actionNames } });
  const sourceOrder = recorded(["deleteSelectedElements", ...fontAndZoom, "autoResize"]);
  assert.deepEqual(observeModule(original), sourceOrder);
  const ordered = checkPhases("source-order", Object.keys(actions));
  assert.equal(ordered.run.status, 0, ordered.run.stdout + ordered.run.stderr);
  assert.equal(ordered.verdict.guarantee, "all-outcomes");
  assert.deepEqual(observeModule(path.join(ordered.out, "source.mjs")), sourceOrder);

  const early = checkPhases("early", textProviders);
  assert.equal(early.run.status, 1, early.run.stdout + early.run.stderr);
  assert.equal(early.verdict.status, "rejected");
  assert.equal(existsSync(early.out), false);
  assert.deepEqual(
    observe("providers-first", [...textProviders, "actionDeleteSelected", "actionTextAutoResize"]),
    recorded([...fontAndZoom, "deleteSelectedElements", "autoResize"])
  );
  assert.deepEqual(
    observe("providers-last", ["actionDeleteSelected", "actionTextAutoResize", ...textProviders]),
    recorded(["deleteSelectedElements", "autoResize", ...fontAndZoom])
  );
});
