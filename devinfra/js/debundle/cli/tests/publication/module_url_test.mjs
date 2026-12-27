import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runDebundle } from "../../check_move.mjs";
import { moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/module_url");
const tmp = process.env.TEST_TMPDIR;

function stage(members) {
  const root = mkdtempSync(path.join(tmp, "module-url-"));
  cpSync(fixture, root, { recursive: true, dereference: true });
  const authored = writePublicationSpec(root, {
    chunks: [
      { id: "main", file: "entry.mjs", roots: [], importOrder: ["constants"], imports: [moduleImport("constants")] },
    ],
    modules: [{ name: "constants", members, imports: [] }],
  });
  return { root, entry: path.join(root, "entry.mjs"), args: authored.args };
}

function observe(tree) {
  const probe = `
    globalThis.URL = class {
      constructor(specifier, base) {
        this.href = base.slice(base.lastIndexOf("/") + 1);
      }
    };
    const entry = await import(process.argv[1]);
    const before = await entry.locate();
    entry.setBase("https://example.invalid/custom.mjs");
    console.log(JSON.stringify([entry.asset, entry.mirror, entry.cdn, entry.sibling, before, await entry.locate(), entry.limit]));
  `;
  const url = pathToFileURL(path.join(tree, "entry.mjs")).href;
  return JSON.parse(execFileSync(process.execPath, ["--input-type=module", "-e", probe, url], { encoding: "utf8" }));
}

test("moving a constant preserves the base passed to the current URL constructor", () => {
  const staged = stage(["limit"]);
  const out = path.join(tmp, "module-url-output");
  const result = runDebundle(["--placement-only", ...staged.args(out)]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "main/constants.mjs"]);
  const original = observe(staged.root);
  assert.deepEqual(original, ["entry.mjs", "entry.mjs", "entry.mjs", "entry.mjs", "entry.mjs", "custom.mjs", 3]);
  assert.deepEqual(observe(out), original);
});

for (const reader of ["asset", "mirror", "cdn", "locate", "sibling"]) {
  test(`refuse to relocate the ${reader} URL reader before publication`, () => {
    const staged = stage([reader]);
    const out = path.join(tmp, `refused-${reader}`);
    const result = runDebundle(staged.args(out));
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, /uses import\(\) or import\.meta and must stay/);
    assert.equal(existsSync(out), false);
  });
}
