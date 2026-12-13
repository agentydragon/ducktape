import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { split, write } from "./react_order_fixture.mjs";

const imports = 'import { interop, load, loadDom, loadJsx } from "./providers.mjs";';
const app = "const app = interop(load());";
const dom = "const dom = interop(loadDom());";
const tool = "const tool = interop(load());";
const namespaces = [imports, app, dom, tool];
const forward = "const button = tool.forwardRef(() => null);";
const context = "const context = app.default.createContext({container: null, id: null});";
const report = `console.log(app !== tool, app.default === tool.default, typeof dom.flushSync,
  button.$$typeof === Symbol.for("react.forward_ref"),
  context._currentValue.container === null, context._currentValue.id === null);`;
const normal = { output: "true true function true true true\n", exports: {} };

const marker = write(
  "marker.mjs",
  `
let calls = 0;
Object.defineProperty(Object.prototype, "__esModule", {
  configurable: true,
  get() {
    if (Object.hasOwn(this, "createContext")) {
      console.log("React");
      if (++calls === 2) throw new TypeError("second React interop");
    } else if (Object.hasOwn(this, "flushSync")) {
      console.log("React DOM");
      throw new RangeError("React DOM interop");
    }
  }
});`
);
const factories = write(
  "factories.mjs",
  `
let calls = 0;
Object.defineProperty(Object.prototype, "__esModule", {
  configurable: true,
  get() {
    if (Object.hasOwn(this, "createContext")) {
      this.forwardRef = () => { throw new TypeError("forwardRef"); };
      this.createContext = () => { throw new RangeError("createContext"); };
    } else if (Object.hasOwn(this, "jsxs") && ++calls === 2) {
      throw new SyntaxError("second JSX conversion");
    }
  }
});`
);
const domError = { output: "React\nReact DOM\n", error: "RangeError" };
const forwardError = { output: "", error: "TypeError" };

test("a second conversion of the same object can throw before DOM interop", () => {
  const observations = `export const sameReact = app.default === tool.default;
    export const distinctNamespaces = app !== tool;
    export const canFlush = typeof dom.flushSync === "function";`;
  const source = write("entry.mjs", [...namespaces, observations].join("\n"));
  write("early.mjs", [imports, tool, "export { tool };"].join("\n"));
  const advanced = write(
    "advanced.mjs",
    ['import { tool } from "./early.mjs";', imports, app, dom, observations].join("\n")
  );
  const expected = { output: "", exports: { canFlush: true, distinctNamespaces: true, sameReact: true } };
  assert.deepEqual(observeModule(source), expected);
  assert.deepEqual(observeModule(advanced), expected);
  assert.deepEqual(observeModule(source, marker), domError);
  assert.deepEqual(observeModule(advanced, marker), { output: "React\nReact\n", error: "TypeError" });
  split("advance-tool", source, { target: "tool.mjs", units: [3], importOrder: ["providers.mjs"] }, true);
});

const loading = { target: "loading.mjs", units: [1, 2, 3] };

test("phases preserve conversion order and the first factory to throw", () => {
  const source = write("main.mjs", [...namespaces, forward, context, report].join("\n"));
  const { out, emitted } = split("phases", source, {
    op: "phases",
    phases: [loading, { target: "button.mjs", units: [4] }, { target: "app.mjs", units: [5] }],
  });
  assert.match(readFileSync(path.join(out, "button.mjs"), "utf8"), /\.forwardRef\(/);
  assert.match(readFileSync(path.join(out, "app.mjs"), "utf8"), /\.createContext\(/);
  for (const file of [source, emitted]) {
    assert.deepEqual(observeModule(file), normal);
    assert.deepEqual(observeModule(file, marker), domError);
    assert.deepEqual(observeModule(file, factories), forwardError);
  }

  const advanced = write("context-first.mjs", [...namespaces, context, forward, report].join("\n"));
  assert.deepEqual(observeModule(advanced), normal);
  assert.deepEqual(observeModule(advanced, factories), { output: "", error: "RangeError" });
  split("advance-context", source, { target: "app.mjs", units: [1, 2, 3, 5], importOrder: ["providers.mjs"] }, true);
});

test("moving forwardRef across the second JSX conversion changes the first exception", () => {
  const first = "const first = interop(loadJsx());";
  const second = "const second = interop(loadJsx());";
  const source = write("jsx.mjs", [...namespaces, first, second, forward, context, report].join("\n"));
  const advanced = write("button-first.mjs", [...namespaces, first, forward, second, context, report].join("\n"));
  assert.deepEqual(observeModule(source), normal);
  assert.deepEqual(observeModule(advanced), normal);
  assert.deepEqual(observeModule(source, factories), { output: "", error: "SyntaxError" });
  assert.deepEqual(observeModule(advanced, factories), forwardError);
  split(
    "advance-button",
    source,
    {
      target: "button.mjs",
      units: [1, 2, 3, 4, 6],
      importOrder: ["providers.mjs"],
    },
    true
  );
});
