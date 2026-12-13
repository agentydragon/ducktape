import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { factory, split, write } from "./react_order_fixture.mjs";

write(
  "namespace.mjs",
  `
import { interop, load } from "./providers.mjs";
export const app = interop(load());
export const primitive = interop(load());
export const keys = ["a", "ul"];`
);

const prototype = write(
  "inherited-setters.mjs",
  `
for (const key of ["Provider", "Consumer"]) {
  Object.defineProperty(Object.prototype, key, {
    configurable: true, set() { throw new RangeError("inherited setter"); },
  });
}`
);

const replace = write(
  "replace.mjs",
  `
const names = Object.getOwnPropertyNames;
const reduce = Array.prototype.reduce;
let api;
Object.getOwnPropertyNames = function (value) {
  if (Object.hasOwn(value, "createContext")) api = value;
  return names(value);
};
Array.prototype.reduce = function (callback, initial) {
  if (this.length === 2 && this[0] === "a" && this[1] === "ul") {
    api.createContext = () => { throw new RangeError("replaced createContext"); };
    console.log("replaced factory");
  }
  return reduce.call(this, callback, initial);
};`
);

const imports = 'import { app, primitive, keys } from "./namespace.mjs";';
const reduce = "const joined = keys.reduce((a, b) => a + b, '');";
const call = "const context = app.default.createContext(null);";
const report = `
const binding = Object.getOwnPropertyDescriptor(app, "default");
console.log("namespace", binding.value === primitive.default, !binding.writable, !binding.configurable,
  Object.getOwnPropertyDescriptor(binding.value, "createContext").writable);
console.log("context", context.Provider === context, context.Consumer._context === context,
  context.$$typeof === Symbol.for("react.context"), context.Consumer.$$typeof === Symbol.for("react.consumer"),
  context._currentValue === null, context._currentValue2 === null, context._threadCount);`;
const normal = { output: "namespace true true true true\ncontext true true true true true true 0\n", exports: {} };
const move = { target: "context.mjs", units: [2], importOrder: ["namespace.mjs"] };

function checkOrder(file) {
  assert.deepEqual(observeModule(file), normal);
  assert.deepEqual(observeModule(file, prototype), normal);
  assert.deepEqual(observeModule(file, replace), { output: "replaced factory\n", error: "RangeError" });
}

test("the reducer can replace the shared factory before the context call", () => {
  const entry = write("entry.mjs", [imports, reduce, call, report].join("\n"));
  checkOrder(entry);
  const advanced = write("advanced.mjs", [imports, call, reduce, report].join("\n"));
  assert.deepEqual(observeModule(advanced), normal);
  assert.deepEqual(observeModule(advanced, replace), { ...normal, output: `replaced factory\n${normal.output}` });
  split("advance", entry, move, true);

  const { out, emitted } = split("phases", entry, {
    op: "phases",
    phases: [
      { target: "primitive.mjs", units: [1] },
      { target: "context.mjs", units: [2] },
    ],
  });
  assert.match(readFileSync(path.join(out, "context.mjs"), "utf8"), /\.createContext\(null\)/);
  checkOrder(emitted);
});

test("a moved wrapper still looks up the live factory after the reducer", () => {
  const entry = write(
    "wrapper.mjs",
    `${imports}
function make() { return app.default.createContext(null); }
${reduce}
const context = make();
${report}`
  );
  const { emitted, out } = split("wrapper", entry, { ...move, units: [1] });
  assert.match(readFileSync(path.join(out, "context.mjs"), "utf8"), /\.createContext\(null\)/);
  checkOrder(entry);
  checkOrder(emitted);
});

test("CoreJS preserves captured tags and fresh context and consumer identities", () => {
  for (const [comparison, ending] of [
    ["===", "normal"],
    ["!==", "threw"],
  ]) {
    const input = write(
      "factory.mjs",
      `${factory}
const first = createContext(null);
const second = createContext(null);
if (first ${comparison} second || first.Consumer === second.Consumer ||
    first.Provider !== first || first.Consumer._context !== first ||
    first.$$typeof !== Symbol.for("react.context") || first.Consumer.$$typeof !== Symbol.for("react.consumer") ||
    first._currentValue !== null || first._currentValue2 !== null || first._threadCount !== 0) {
  throw new Error("incorrect context");
}`
    );
    const { verdict, emitted } = split(ending, input, { target: "tag.mjs", units: [0] });
    assert.equal(verdict.reference.end, ending);
    const expected = ending === "normal" ? { output: "", exports: {} } : { output: "", error: "Error" };
    for (const file of [input, emitted]) assert.deepEqual(observeModule(file, prototype), expected);
  }
});
