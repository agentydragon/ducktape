import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { acorn } from "../../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../../frontend/scope_metadata.mjs";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const tmp = process.env.TEST_TMPDIR;
const editor = readFileSync(path.join(bundle, "chunk-PN7KOLDJ.js"), "utf8");
const units = topLevelStatements(parseModule(editor, acorn.parse).ast).map(({ node }) => node);
const text = ({ start, end }) => editor.slice(start, end);
const decl = (ordinal) => `${units[ordinal].kind} ${text(units[ordinal].declarations[0])};`;

// Keep the actual imports of the field helper, clsx, Rough.js and esbuild, the
// CommonJS runtime factories, and the __toESM namespace used by createIcon.
const imports = units.slice(1, 5);
const files = imports.map((node) => node.source.value);
for (const file of files) copyFileSync(path.join(bundle, file), path.join(tmp, file));
writeFileSync(path.join(tmp, "package.json"), '{"type":"module"}');
const setup = [...imports.map(text), ...[16, 17, 332].map(decl)];
const shapeCache = [decl(674), text(units[675])];
const icons = [679, 680, 682].map(decl);
const icon = units[682].declarations[0].id.name;
const report = `console.log(${icon}.type, ${icon}.props.viewBox, ${icon}.props.children.props.children.map(e => e.type).join(","));`;
function entry(name, body) {
  const file = path.join(tmp, name + ".mjs");
  writeFileSync(file, [...setup, ...body, report].join("\n"));
  return file;
}
const original = entry("entry", [...shapeCache, ...icons]);
const advanced = entry("advanced", [...icons, ...shapeCache]);
const ordinary = { output: "svg 0 0 24 24 path,rect,line,path,path\n", exports: {} };
assert.deepEqual(observeModule(original), ordinary);
assert.deepEqual(observeModule(advanced), ordinary);

function split(name, ordinals, dependencies, status) {
  const op = path.join(tmp, name + ".json");
  const out = path.join(tmp, name);
  writeFileSync(
    op,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "icons.mjs",
        units: ordinals,
        importOrder: dependencies.map((file) => path.basename(file)),
      },
    ])
  );
  const result = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--host-promise", "ecmascript", "--host-promise", "import-meta-absent-env", original, op, out],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  assert.equal(result.status, status, result.stdout + result.stderr);
  return { out, verdict: JSON.parse(result.stdout) };
}

// Source ids 4–6 install the runtime, 7–8 initialize ShapeCache, 9–11 build the icon.
const ordered = split("ordered", [4, 5, 6, 7, 8, 9, 10, 11], files, 0);
const emitted = path.join(ordered.out, "entry.mjs");
assert.deepEqual(observeModule(emitted), ordinary);
const early = split("early", [4, 5, 6, 9, 10, 11], [files[1], files[3]], 1);
const failure = early.verdict.refusal.scheduleFailure;
assert.equal(failure.obligationCode, "structural_initializer_may_throw_ahead");
assert.equal(failure.pivotUnit, 11);
assert.equal(existsSync(early.out), false);

// The Rough.js constructor in ShapeCache's first field initializer assigns to
// this.defaultOptions in strict mode. An inherited read-only property rejects it.
const competingThrow = 'Object.defineProperty(Object.prototype, "defaultOptions", { value: 0 });';
for (const [name, install, output, error] of [
  [
    "namespace",
    // React assigns exports.jsxs = factory. The inherited setter installs an own
    // getter on those exports; __copyProps forwards its namespace read to it.
    `Object.defineProperty(Object.prototype, "jsxs", { set(factory) {
      const exports = this;
      if (exports.jsx !== factory || typeof factory !== "function") throw new Error("wrong factory");
      Object.defineProperty(exports, "jsxs", { enumerable: true, get() {
        if (this !== exports) throw new Error("wrong receiver");
        console.log("jsxs");
        throw new SyntaxError("forwarded export");
      } });
    } });`,
    "jsxs\n",
    "SyntaxError",
  ],
  [
    "first-child",
    // (0, namespace.jsx)("path", props) reaches the real React factory with
    // an omitted third argument. Check exactly which props reach its key read.
    `Object.defineProperty(Object.prototype, "key", { get() {
      console.log(this.stroke, this.d, this.fill);
      throw new RangeError("path key");
    } });`,
    "none M0 0h24v24H0z none\n",
    "RangeError",
  ],
]) {
  const host = path.join(tmp, name + ".mjs");
  writeFileSync(host, install);
  assert.deepEqual(observeModule(original, host), { output, error });
  writeFileSync(host, [competingThrow, install].join("\n"));
  const sourceOutcome = { output: "", error: "TypeError" };
  assert.deepEqual(observeModule(original, host), sourceOutcome);
  assert.deepEqual(observeModule(emitted, host), sourceOutcome);
  assert.deepEqual(observeModule(advanced, host), { output, error });
}
