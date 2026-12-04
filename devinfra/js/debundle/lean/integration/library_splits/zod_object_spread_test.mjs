import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import * as acorn from "acorn";
import * as eslintScope from "eslint-scope";
import { dumpParsed } from "../../translation/annotated_estree.mjs";
import { parseModule, topLevelStatements } from "../../translation/scope_metadata.mjs";
import { sha256 } from "./source_ownership.mjs";

const [sourceArg] = process.argv.slice(2);
const source = path.resolve(sourceArg);
const dir = process.env.TEST_TMPDIR;
const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
const parse = (code) => parseModule(code, acorn.parse, eslintScope);
const put = (name, content) => {
  const file = path.join(dir, name);
  writeFileSync(file, content);
  return file;
};
const readJson = (file) => JSON.parse(readFileSync(file));
const load = (file) => import(pathToFileURL(file).href);

const code = readFileSync(source, "utf8");
const { zod: pin } = readJson(new URL("./source_pins.json", import.meta.url));
assert.equal(sha256(code), pin.sha256);
const full = parse(code);
const units = topLevelStatements(full.ast);
assert.equal(units.length, pin.units);
const unit = units[52];
assert.deepEqual([unit.start, unit.end, unit.node.id.name], [36686, 37168, "normalizeParams"]);
const exactBody = code.slice(unit.start, unit.end);
const [sourceShape] = JSON.parse(
  execFileSync(process.env.LINKED_INPUT_CHECKER, {
    input:
      JSON.stringify([
        {
          kind: "singletonSourceShape",
          input: { source: dumpParsed(full, { includeOpaqueCaptures: true }), entry: "entry.mjs" },
        },
      ]) + "\n",
    encoding: "utf8",
    maxBuffer: 32 * 1024 * 1024,
  })
);
assert(sourceShape.error || sourceShape.output);
const prelude = "function enabled(value) { return value === true; }\n";
const projection = (body) => prelude + body + "\nexport { enabled, normalizeParams };\n";
const exact = projection(exactBody);
const exactProbe = await load(put("exact-unit.mjs", exact));
const { z } = await load(source);
assert.equal(z.string({ error: "copied" }).safeParse(8).error.issues[0].message, "copied");
assert.equal(exactProbe.normalizeParams({ error: "copied" }).error(), "copied");

const shape = (body) => `function normalizeParams(params) { if (enabled(true)) return ${body}; }`;
const zodSpread = unit.node.body.body.findLast(
  ({ type, consequent }) =>
    type === "IfStatement" &&
    consequent.type === "ReturnStatement" &&
    consequent.argument?.type === "ObjectExpression" &&
    consequent.argument.properties[0]?.type === "SpreadElement"
).consequent.argument;
const spread = code.slice(zodSpread.start, zodSpread.end);
assert.equal(spread, "{ ...params, error: () => params.error }");
const control = projection(shape(spread));
const controlSource = put("spread.mjs", control);

function observe({ enabled, normalizeParams }) {
  assert.equal(enabled(true), true);
  const order = [];
  const hidden = Symbol("hidden");
  const symbol = Symbol("copied");
  const prototype = {
    set __proto__(_) {
      assert.fail("used the inherited setter");
    },
    inherited: true,
  };
  const value = {
    __proto__: prototype,
    get later() {
      order.push("later");
      return "later";
    },
    get 3() {
      order.push("index");
      delete this.later;
      this.newKey = true;
      return this.marker;
    },
    marker: "receiver",
    error: "original",
    get [symbol]() {
      order.push("symbol");
      return this.marker;
    },
  };
  Object.defineProperty(value, hidden, { enumerable: false, value: "hidden" });
  Object.defineProperty(value, "__proto__", { enumerable: true, value: "own", configurable: true });
  const copy = normalizeParams(value);
  assert.deepEqual(order, ["index", "symbol"]);
  assert.deepEqual(Reflect.ownKeys(copy), ["3", "marker", "error", "__proto__", symbol]);
  assert.equal(Object.getPrototypeOf(copy), Object.prototype);
  for (const key of ["3", "marker", "__proto__", symbol]) {
    assert.deepEqual(Object.getOwnPropertyDescriptor(copy, key), {
      value: key === "__proto__" ? "own" : "receiver",
      writable: true,
      enumerable: true,
      configurable: true,
    });
  }
  assert.equal(copy.error(), "original");
  value.error = "changed";
  assert.equal(copy.error(), "changed");

  const thrown = {};
  const abrupt = {
    error: "enter the spread branch",
    get before() {
      order.push("before");
      return 1;
    },
    get stop() {
      order.push("stop");
      throw thrown;
    },
    get after() {
      order.push("after");
      return 3;
    },
  };
  assert.throws(
    () => normalizeParams(abrupt),
    (error) => error === thrown
  );
  assert.deepEqual(order, ["index", "symbol", "before", "stop"]);
}
observe(exactProbe);
observe(await load(controlSource));

const entryText = control;
const declaration = parse(entryText).ast.body.find(
  ({ type, id }) => type === "FunctionDeclaration" && id.name === "normalizeParams"
);
const copy = declaration.body.body[0].consequent.argument;
assert.equal(copy.type, "ObjectExpression");
const [sourceField, override] = copy.properties;
assert.equal(sourceField.type, "SpreadElement");
assert.equal(override.type, "Property");
const changedEntry = put(
  "reversed-copy.mjs",
  entryText.slice(0, sourceField.start) +
    entryText.slice(override.start, override.end) +
    ", " +
    entryText.slice(sourceField.start, sourceField.end) +
    entryText.slice(override.end)
);
const changedApi = await load(changedEntry);
const originalParams = { error: "original" };
const changedParams = changedApi.normalizeParams(originalParams);
assert.equal(changedParams.error, "original");
writeFileSync(
  path.join(artifacts, "zod-object-spread.json"),
  JSON.stringify(
    {
      sha256: pin.sha256,
      ordinal: 52,
      start: unit.start,
      end: unit.end,
      fullSourceShape: sourceShape.error ?? "decoded",
    },
    null,
    2
  ) + "\n"
);
