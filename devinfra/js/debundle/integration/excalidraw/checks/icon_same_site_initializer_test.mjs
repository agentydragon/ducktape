import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const tmp = process.env.TEST_TMPDIR;
function write(name, source) {
  const file = path.join(tmp, name);
  writeFileSync(file, source);
  return file;
}

const factory = "const makeIcon = () => ({ mirrored: ({}).mirror === true, key: ({}).key });";
const entry = write(
  "entry.mjs",
  `
  import "./reader.mjs";
  ${factory}
  const cache = {};
  cache.options = 1;
  var icon = makeIcon();
  export function readIcon() { return icon; }
`
);
write(
  "reader.mjs",
  `
  import { readIcon } from "./entry.mjs";
  export { readIcon };
  console.log("early", typeof readIcon());
`
);

// Move the factory, keeping the call and the private var in the entry.
const move = write(
  "move.json",
  JSON.stringify([
    {
      source: "entry.mjs",
      target: "icons.mjs",
      units: [1],
      importOrder: [],
      imports: { "entry.mjs": ["reader.mjs", "icons.mjs"] },
    },
  ])
);
const out = path.join(tmp, "out");
const verdict = execFileSync(process.env.OPERATIONS, ["--placement-only", entry, move, out], { encoding: "utf8" });
assert.deepEqual(JSON.parse(verdict).modules.toSorted(), ["entry.mjs", "icons.mjs", "reader.mjs"]);

function probe(dir, ...preloads) {
  const file = write(
    path.join(dir, "probe.mjs"),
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

const effects = write(
  "effects.mjs",
  `
  Object.defineProperty(Object.prototype, "options", { set() {
    console.log("setup");
    Object.defineProperty(Object.prototype, "mirror", { get() { console.log("mirror"); return true; } });
  } });
`
);
const failIcon = write(
  "fail-icon.mjs",
  `
  globalThis.iconError = new RangeError("icon key");
  Object.defineProperty(Object.prototype, "key", { get() { throw globalThis.iconError; } });
`
);
const failSetup = write("fail-setup.mjs", 'Object.defineProperty(Object.prototype, "options", { value: 0 });');
const ordinary = { names: ["readIcon"], linked: true, stable: true, icon: { mirrored: false } };
const mirrored = { ...ordinary, icon: { mirrored: true } };
const iconError = { output: "early undefined\n", exports: { result: "same error" } };
for (const dir of [".", "out"]) {
  assert.deepEqual(probe(dir), { output: "early undefined\n", exports: { result: ordinary } });
  assert.deepEqual(probe(dir, effects), { output: "early undefined\nsetup\nmirror\n", exports: { result: mirrored } });
  assert.deepEqual(probe(dir, failIcon), iconError);
  assert.deepEqual(probe(dir, failSetup, failIcon), {
    output: "early undefined\n",
    exports: { result: "setup failed" },
  });
}

// Eager construction in the dependency misses setup and reverses the competing throws.
write("icons.mjs", `${factory} export const value = makeIcon();`);
write(
  "entry.mjs",
  `
  import "./reader.mjs";
  import { value } from "./icons.mjs";
  const cache = {};
  cache.options = 1;
  var icon = value;
  export function readIcon() { return icon; }
`
);
assert.deepEqual(probe("."), { output: "early undefined\n", exports: { result: ordinary } });
assert.deepEqual(probe(".", effects), { output: "early undefined\nsetup\n", exports: { result: ordinary } });
assert.deepEqual(probe(".", failSetup, failIcon), iconError);
