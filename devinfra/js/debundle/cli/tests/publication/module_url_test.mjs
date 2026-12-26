import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/module_url");
const tmp = process.env.TEST_TMPDIR;

function split(operations, out) {
  return spawnSync(process.env.DEBUNDLE, ["--placement-only", path.join(fixture, "entry.mjs"), operations, out], {
    encoding: "utf8",
  });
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
  const out = path.join(tmp, "split");
  const result = split(path.join(fixture, "operations.json"), out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["constants.mjs", "entry.mjs"]);
  const original = observe(fixture);
  assert.deepEqual(original, ["entry.mjs", "entry.mjs", "entry.mjs", "entry.mjs", "entry.mjs", "custom.mjs", 3]);
  assert.deepEqual(observe(out), original);
});

for (const [i, reader] of ["path-absolute", "absolute", "scheme-relative", "deferred", "relative"].entries()) {
  const unit = i + 1;
  test(`refuse to relocate the ${reader} URL reader before publication`, () => {
    const operations = path.join(tmp, `${reader}.json`);
    const out = path.join(tmp, `refused-${reader}`);
    writeFileSync(
      operations,
      JSON.stringify([
        {
          source: "entry.mjs",
          target: "assets/urls.mjs",
          units: [unit],
          importOrder: [],
          imports: { "entry.mjs": ["assets/urls.mjs"] },
        },
      ])
    );
    const result = split(operations, out);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.ok(
      JSON.parse(result.stdout).refusal.reason.startsWith(
        `move 1: unit ${unit} uses import() or import.meta and must stay in its original module`
      )
    );
    assert.equal(existsSync(out), false);
  });
}
