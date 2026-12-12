import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";
import { sha256 } from "./source_ownership.mjs";

const [sourceArg] = process.argv.slice(2);
const source = path.resolve(sourceArg);
const dir = process.env.TEST_TMPDIR;
const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
function spreadSite(file, start, end) {
  const sites = JSON.parse(execFileSync(process.env.NATIVE_JS, ["object-spread-sites", file], { encoding: "utf8" }));
  const inside = sites.filter((site) => start <= site.object.start && site.object.end <= end);
  assert.equal(inside.length, 1);
  return inside[0];
}
const put = (name, content) => {
  const file = path.join(dir, name);
  writeFileSync(file, content);
  return file;
};
const readJson = (file) => JSON.parse(readFileSync(file));
const load = (file) => import(pathToFileURL(file).href);

const full = parseModule(source);
const code = full.sourceText;
const { zod: pin } = readJson(new URL("./source_pins.json", import.meta.url));
assert.equal(sha256(code), pin.sha256);
const units = topLevelStatements(full);
assert.equal(units.length, pin.units);
const unit = units[52];
assert.deepEqual([unit.start, unit.end, unit.node.id.name], [36686, 37168, "normalizeParams"]);
const exactBody = code.slice(unit.start, unit.end);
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
assert.equal(zodSpread.properties.length, 2);
const { object } = spreadSite(source, unit.start, unit.end);
const spread = code.slice(object.start, object.end);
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
const declaration = parseModule(controlSource).body.find(
  ({ type, id }) => type === "FunctionDeclaration" && id.name === "normalizeParams"
);
const copy = declaration.body.body[0].consequent.argument;
assert.equal(copy.type, "ObjectExpression");
assert.deepEqual(
  copy.properties.map((member) => member.type),
  ["SpreadElement", "Property"]
);
const { members } = spreadSite(controlSource, declaration.start, declaration.end);
assert.deepEqual(
  members.map(({ start, end }) => entryText.slice(start, end)),
  ["...params", "error: () => params.error"]
);
const [sourceField, override] = members;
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
    },
    null,
    2
  ) + "\n"
);
