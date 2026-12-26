import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { copyFileSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { standardBuiltins } from "../../check_move.mjs";

const tmp = process.env.TEST_TMPDIR;
copyFileSync(new URL("./icon_jsx_fixture.mjs", import.meta.url), path.join(tmp, "runtime.mjs"));
const imports = 'import { defaults, icon, jsx, props } from "./runtime.mjs";';
const runtime = "const runtime = { memo: () => ({ displayName: null }) };";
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

const entry = path.join(tmp, "icons.mjs");
const early = path.join(tmp, "early.mjs");
writeFileSync(entry, [imports, runtime, setup, elements, results].join("\n"));
writeFileSync(early, [imports, runtime, elements, setup, results].join("\n"));

const spec = path.join(tmp, "phases.json");
const out = path.join(tmp, "phases");
writeFileSync(
  spec,
  JSON.stringify([
    {
      op: "phases",
      source: "icons.mjs",
      phases: [
        { target: "setup.mjs", units: [1, 2], importOrder: ["runtime.mjs"] },
        { target: "elements.mjs", units: [3, 4, 5, 6, 7, 8, 9], importOrder: ["setup.mjs", "runtime.mjs"] },
      ],
      imports: { "icons.mjs": ["runtime.mjs", "elements.mjs"], "runtime.mjs": [] },
    },
  ])
);
execFileSync(process.env.DEBUNDLE, ["--placement-only", ...standardBuiltins, entry, spec, out]);
const emitted = path.join(out, "icons.mjs");
assert.match(readFileSync(path.join(out, "setup.mjs"), "utf8"), /globalThis\.onSetup\(/);
const moved = readFileSync(path.join(out, "elements.mjs"), "utf8");
assert.match(moved, /icon\(/);
assert.match(moved, /runtime\.memo\(/);
assert.match(readFileSync(emitted, "utf8"), /from "\.\/elements\.mjs"/);

const normal = {
  classes: ["", ""],
  keys: [null, null, null, null],
  reused: [true, false],
  name: null,
  children: ["path", "rect"],
};

// Each observation runs in a fresh process. Only the position of setup changes.
function check(effect, expected) {
  const host = path.join(tmp, "host.mjs");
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
