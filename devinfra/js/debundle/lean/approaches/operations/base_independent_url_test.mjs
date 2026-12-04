import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/base_independent_url");
const tmp = process.env.TEST_TMPDIR;

const probe = `
const entryUrl = process.argv[1];
const entry = await import(entryUrl);
console.log(JSON.stringify({
  asset: entry.asset,
  mirror: entry.mirror,
  located: await entry.locate("c.js"),
  siblingBesideEntry: entry.sibling === new URL("./a.js", entryUrl).href,
}));
`;

function observe(tree) {
  return execFileSync(
    process.execPath,
    ["--input-type=module", "-e", probe, pathToFileURL(path.join(tree, "entry.mjs")).href],
    { encoding: "utf8" }
  );
}

function split(operations, out) {
  return spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], { encoding: "utf8" });
}

test("move origin-relative new URL(…, import.meta.url) readers into a subdirectory", () => {
  const out = path.join(tmp, "split");
  const result = split(path.join(fixture, "operations.json"), out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["assets/urls.mjs", "entry.mjs"]);
  const original = observe(fixture);
  assert.equal(
    original,
    "entry file:///static/a.js https://cdn.example.invalid/b.js 3\n" +
      JSON.stringify({
        asset: "file:///static/a.js",
        mirror: "https://cdn.example.invalid/b.js",
        located: "/static/c.js",
        siblingBesideEntry: true,
      }) +
      "\n"
  );
  assert.equal(observe(out), original);
});

test("refuse moving a relative new URL(…, import.meta.url) reader before publication", () => {
  const operations = path.join(tmp, "relative.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "assets/urls.mjs", units: [3] }]));
  const out = path.join(tmp, "refused");
  const result = split(operations, out);
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /unit 3 uses import\(\) or import\.meta and must stay/);
  assert.equal(existsSync(out), false);
});
