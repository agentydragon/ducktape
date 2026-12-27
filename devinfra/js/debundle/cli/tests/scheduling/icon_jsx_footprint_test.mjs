import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const runtime = readFileSync(new URL("./icon_jsx_fixture.mjs", import.meta.url), "utf8");
const imports = 'import { defaults, icon, jsx, props } from "./runtime.mjs";';
const setup = "globalThis.onSetup(runtime, defaults);";
const elements = `
  const wrapped = icon(props());
  const fixed = icon(props({ mirror: false }));
  const plain = props();
  const supplied = props({ key: undefined });
  const direct = jsx("svg", plain);
  const explicit = jsx("svg", supplied);
  const component = runtime.memo();
`;
const results = `
  export const classes = [wrapped.props.className, fixed.props.className];
  export const keys = [wrapped.key, fixed.key, direct.key, explicit.key];
  export const reused = [direct.props === plain, explicit.props === supplied];
  export const name = component.displayName;
  export const children = wrapped.props.children.props.children.map(child => child.type);
`;
const definition = "const runtime = { memo: () => ({ displayName: null }) };";
const source = [imports, definition, setup, elements, results].join("\n");
const earlySource = [imports, definition, elements, setup, results].join("\n");

const { entry, out, verdict } = runSelectorSpec({
  source,
  files: { "runtime.mjs": runtime },
  chunks: [{ name: "runtime", file: "runtime.mjs" }],
  entryChunkImports: ["runtime"],
  owners: [
    {
      name: "icons",
      bindings: ["runtime", "wrapped", "fixed", "plain", "supplied", "direct", "explicit", "component"],
      imports: [{ chunk: "runtime" }],
      sourceMatches: [{ match: setup, claimStatement: true }],
    },
  ],
  host: { builtins: ["ecmascript"] },
  mode: "placement_only",
});
assert.equal(verdict.status, "accepted");
assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/icons.mjs", "runtime.mjs"]);

const early = path.join(path.dirname(entry), "early.mjs");
writeFileSync(early, earlySource);
const emitted = path.join(out, "entry.mjs");
const normal = {
  classes: ["", ""],
  keys: [null, null, null, null],
  reused: [true, false],
  name: null,
  children: ["path", "rect"],
};

function check(effect, expected) {
  const host = path.join(path.dirname(entry), "host.mjs");
  writeFileSync(host, `globalThis.onSetup = (runtime, defaults) => { ${effect} };`);
  assert.deepEqual(observeModule(early, host), { output: "", exports: normal }, effect);
  assert.deepEqual(observeModule(entry, host), expected, effect);
  assert.deepEqual(observeModule(emitted, host), expected, effect);
}

check("", { output: "", exports: normal });
check("defaults.mirror = true;", { output: "", exports: { ...normal, classes: ["rtl-mirror", ""] } });
check('defaults.key = "late";', {
  output: "",
  exports: { ...normal, keys: ["late", "late", "late", null], reused: [false, false] },
});
check('runtime.memo = () => ({ displayName: "late" });', { output: "", exports: { ...normal, name: "late" } });
for (const key of ["key", "ref"]) {
  check(
    `Object.defineProperty(defaults, "${key}", {
      get() { console.log("${key}"); throw new RangeError(); }
    });`,
    { output: key + "\n", error: "RangeError" }
  );
}
