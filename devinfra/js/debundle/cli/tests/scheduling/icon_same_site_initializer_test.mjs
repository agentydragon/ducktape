import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const factory = "const makeIcon = () => ({ mirrored: ({}).mirror === true, key: ({}).key });";
const reader = `
  import { readIcon } from "./entry.mjs";
  export { readIcon };
  console.log("early", typeof readIcon());
`;

const source = `
  import "./reader.mjs";
  ${factory}
  const cache = {};
  cache.options = 1;
  var icon = makeIcon();
  export function readIcon() { return icon; }
`;
const split = runSelectorSpec({
  source,
  files: { "reader.mjs": reader },
  chunks: [{ name: "reader", file: "reader.mjs", imports: ["main"] }],
  entryImports: [{ chunk: "reader" }, "icons"],
  owners: [{ name: "icons", bindings: ["makeIcon"] }],
  host: { builtins: ["ecmascript"] },
  mode: "placement_only",
});
assert.deepEqual(split.verdict.modules.toSorted(), ["entry.mjs", "main/icons.mjs", "reader.mjs"]);

function probe(entryFile, ...preloads) {
  const file = path.join(path.dirname(entryFile), "probe.mjs");
  writeFileSync(
    file,
    `
    export const result = await import("./entry.mjs").then(async entry => {
      const reader = await import("./reader.mjs");
      const icon = entry.readIcon();
      return {
        names: Object.keys(entry),
        linked: reader.readIcon === entry.readIcon,
        stable: reader.readIcon() === icon,
        icon,
      };
    }, error => {
      if (error === globalThis.iconError) return "same error";
      if (error instanceof TypeError && error.message.includes("options")) return "setup failed";
      throw error;
    });
  `
  );
  return observeModule(file, ...preloads);
}

const effects = path.join(path.dirname(split.entry), "effects.mjs");
writeFileSync(
  effects,
  `
  Object.defineProperty(Object.prototype, "options", { set() {
    console.log("setup");
    Object.defineProperty(Object.prototype, "mirror", { get() { console.log("mirror"); return true; } });
  } });
`
);
const failIcon = path.join(path.dirname(split.entry), "fail-icon.mjs");
writeFileSync(
  failIcon,
  `
  globalThis.iconError = new RangeError("icon key");
  Object.defineProperty(Object.prototype, "key", { get() { throw globalThis.iconError; } });
`
);
const failSetup = path.join(path.dirname(split.entry), "fail-setup.mjs");
writeFileSync(failSetup, 'Object.defineProperty(Object.prototype, "options", { value: 0 });');
const ordinary = { names: ["readIcon"], linked: true, stable: true, icon: { mirrored: false } };
const mirrored = { ...ordinary, icon: { mirrored: true } };
const iconError = { output: "early undefined\n", exports: { result: "same error" } };
for (const entryFile of [split.entry, path.join(split.out, "entry.mjs")]) {
  assert.deepEqual(probe(entryFile), { output: "early undefined\n", exports: { result: ordinary } });
  assert.deepEqual(probe(entryFile, effects), {
    output: "early undefined\nsetup\nmirror\n",
    exports: { result: mirrored },
  });
  assert.deepEqual(probe(entryFile, failIcon), iconError);
  assert.deepEqual(probe(entryFile, failSetup, failIcon), {
    output: "early undefined\n",
    exports: { result: "setup failed" },
  });
}

test("eager construction in an owner module keeps the later setup observable", () => {
  const eager = `
    import "./reader.mjs";
    ${factory}
    const value = makeIcon();
    var icon = value;
    export function readIcon() { return icon; }
  `;
  const result = runSelectorSpec({
    source: eager,
    files: { "reader.mjs": reader },
    chunks: [{ name: "reader", file: "reader.mjs", imports: ["main"] }],
    entryImports: [{ chunk: "reader" }, "icons"],
    owners: [{ name: "icons", bindings: ["makeIcon", "value"] }],
    host: { builtins: ["ecmascript"] },
    mode: "placement_only",
  });
  assert.deepEqual(probe(result.entry), { output: "early undefined\n", exports: { result: ordinary } });
});
