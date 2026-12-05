import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const fixtures = path.join(import.meta.dirname, "fixtures", "import_cycles");
const tmp = process.env.TEST_TMPDIR;

/** `edit` may change the copied input before the split. */
function split(name, run = name, edit = () => {}) {
  const input = path.join(tmp, `${run}-input`);
  cpSync(path.join(fixtures, name), input, { recursive: true, dereference: true });
  edit(input);
  const out = path.join(tmp, `${run}-out`);
  const result = spawnSync(
    process.env.OPERATIONS,
    [path.join(input, "entry.mjs"), path.join(input, "operations.json"), out],
    { encoding: "utf8" }
  );
  return { input, out, result };
}

const execute = (tree) => execFileSync(process.execPath, [path.join(tree, "entry.mjs")], { encoding: "utf8" });

for (const [name, modules, output] of [
  // An original cycle of hoisted functions, split twice; each worker joins the cycle.
  ["hoisted", ["entry.mjs", "odd-impl.mjs", "odd.mjs", "parity.mjs"], "odd true\nentry 4 true\n"],
  // The worker's arrow reads the entry's `const` only when called, after it is initialized.
  ["lazy_const", ["describe.mjs", "entry.mjs"], "items: 3\n"],
  // The facade pattern: move the entry body into `main.mjs`, whose exports are
  // free, then peel from it. The cycle joins two workers.
  ["facade", ["describe.mjs", "entry.mjs", "main.mjs"], "items: 3\n"],
]) {
  test(`accept the ${name} import cycle with the original Node behaviour`, () => {
    const { input, out, result } = split(name);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(JSON.parse(result.stdout).modules.sort(), modules);
    assert.equal(execute(input), output);
    assert.equal(execute(out), output);
  });
}

test("refuse a cycle that would read a const before its initialization", () => {
  // The worker runs before the entry, so its top-level read of `base` would throw.
  const { out, result } = split("early_read");
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /operation 1: .*(throw ahead|source order)/);
  assert.equal(existsSync(out), false);
});

test("refuse a lazy read of a binding the entry does not export", () => {
  // Without the facade, the entry would have to export its private `label`.
  const { out, result } = split("facade", "private-lazy", (input) =>
    writeFileSync(
      path.join(input, "operations.json"),
      JSON.stringify([{ source: "entry.mjs", target: "describe.mjs", units: [0], importOrder: ["entry.mjs"] }])
    )
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(
    JSON.parse(result.stdout).reason,
    /operation 1: .*import cycle between describe\.mjs and entry\.mjs; entry exports do not resolve/
  );
  assert.equal(existsSync(out), false);
});

test("refuse a top-level await in a cycle, whose asynchronous order the model omits", () => {
  const { out, result } = split("hoisted", "top-level-await", (input) => {
    const odd = path.join(input, "odd.mjs");
    writeFileSync(odd, readFileSync(odd, "utf8") + "await 0;\n");
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /await/);
  assert.equal(existsSync(out), false);
});
