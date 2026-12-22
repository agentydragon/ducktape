import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/dynamic_import_request");
const tmp = process.env.TEST_TMPDIR;

// Run the module's top level, then the pinned methods' requests and super calls.
const probe = `
const module = await import(process.argv[1]);
const instance = new (module.Widget ?? module.Derived)();
const [parentName, request] = instance.load();
console.log(JSON.stringify({
  name: instance.name(),
  parentName,
  marker: (await request).marker,
  opened: instance.open && (await instance.open()).marker,
  asset: module.asset,
  limit: module.limit,
  size: module.size,
}));
`;

function observe(tree, entry) {
  return execFileSync(process.execPath, ["--input-type=module", "-e", probe, pathToFileURL(path.join(tree, entry))], {
    encoding: "utf8",
  });
}

function split(entry, operations, out) {
  return spawnSync(process.env.OPERATIONS, ["--placement-only", path.join(fixture, entry), operations, out], {
    encoding: "utf8",
  });
}

// The deployment serves the lazily loaded module beside the output, unchanged.
function serveSibling(out) {
  assert.equal(existsSync(path.join(out, "sibling.mjs")), false);
  copyFileSync(path.join(fixture, "sibling.mjs"), path.join(out, "sibling.mjs"));
}

test("move units out of an import-free module around a subclass that requests import() and an import.meta.url reader", () => {
  const out = path.join(tmp, "vendor");
  const result = split("vendor.mjs", path.join(fixture, "vendor_operations.json"), out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["base.mjs", "limit.mjs", "vendor.mjs"]);
  serveSibling(out);
  const original = observe(fixture, "vendor.mjs");
  assert.equal(
    original,
    "vendor derived base /static/x.js 3\n" +
      JSON.stringify({
        name: "derived base",
        parentName: "base",
        marker: "sibling",
        asset: "/static/x.js",
        limit: 3,
      }) +
      "\n"
  );
  assert.equal(observe(out, "vendor.mjs"), original);
});

test("move a unit of a graph entry around its subclass that requests import() and calls super", () => {
  const out = path.join(tmp, "entry");
  const result = split("entry.mjs", path.join(fixture, "entry_operations.json"), out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "size.mjs", "vendor.mjs"]);
  serveSibling(out);
  const original = observe(fixture, "entry.mjs");
  assert.equal(
    original,
    "vendor derived base /static/x.js 3\nentry widget derived base 7\n" +
      JSON.stringify({
        name: "widget derived base",
        parentName: "base",
        marker: "sibling",
        opened: "sibling",
        size: 4,
      }) +
      "\n"
  );
  assert.equal(observe(out, "entry.mjs"), original);
});

test("move the subclass that requests import() and calls super into another directory", () => {
  const operations = path.join(tmp, "widget.json");
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "widgets/widget.mjs",
        units: [1],
        importOrder: ["vendor.mjs"],
        imports: { "entry.mjs": ["vendor.mjs", "widgets/widget.mjs"] },
      },
    ])
  );
  const out = path.join(tmp, "widget");
  const result = split("entry.mjs", operations, out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "vendor.mjs", "widgets/widget.mjs"]);
  assert.match(readFileSync(path.join(out, "widgets/widget.mjs"), "utf8"), /import\("\.\.\/sibling\.mjs"\)/);
  serveSibling(out);
  assert.equal(observe(out, "entry.mjs"), observe(fixture, "entry.mjs"));
});

for (const [name, entry, move, refusal] of [
  [
    "move into the requested module",
    "vendor.mjs",
    { units: [3], target: "sibling.mjs", importOrder: [], imports: { "vendor.mjs": ["sibling.mjs"] } },
    /`sibling.mjs`/,
  ],
]) {
  test(`refuse ${name} before publication`, () => {
    const operations = path.join(tmp, `${name}.json`);
    writeFileSync(operations, JSON.stringify([{ source: entry, target: "moved.mjs", ...move }]));
    const out = path.join(tmp, `refused-${name}`);
    const result = split(entry, operations, out);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, refusal);
    assert.equal(existsSync(out), false);
  });
}

test("evaluate a class with a pinned module URL while relocating a neighboring declaration", async () => {
  const input = path.join(tmp, "pinned-class-input");
  mkdirSync(input);
  const entry = path.join(input, "entry.mjs");
  const operations = path.join(input, "operations.json");
  writeFileSync(
    entry,
    `const limit = 3;
var LocationInfo = class Origin {
  static path() { return import.meta.url; }
};
export {limit, LocationInfo};
`
  );
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "limit.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["limit.mjs"] },
      },
    ])
  );
  const out = path.join(tmp, "pinned-class-output");
  const result = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "limit.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const url = pathToFileURL(file).href;
    const { LocationInfo, limit } = await import(url);
    assert.equal(limit, 3);
    assert.equal(LocationInfo.name, "Origin");
    assert.equal(LocationInfo.path(), url);
  }

  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "location.mjs",
        units: [1],
        importOrder: [],
        imports: { "entry.mjs": ["location.mjs"] },
      },
    ])
  );
  const refused = path.join(tmp, "pinned-class-refusal");
  const relocation = spawnSync(process.env.OPERATIONS, [entry, operations, refused], { encoding: "utf8" });
  assert.equal(relocation.status, 1, relocation.stdout + relocation.stderr);
  assert.match(JSON.parse(relocation.stdout).reason, /unit 1 uses import\(\) or import\.meta and must stay/);
  assert.equal(existsSync(refused), false);
});

test("move and rename a binding captured only by dynamic import options", async () => {
  const input = path.join(tmp, "import-options-input");
  mkdirSync(input);
  const entry = path.join(input, "entry.mjs");
  const operations = path.join(input, "operations.json");
  const payload = path.join(input, "payload.json");
  writeFileSync(
    entry,
    `const format = "json";
export function load() {
  return import("./payload.json", { with: { type: format } });
}
`
  );
  writeFileSync(payload, '{"marker":"json payload"}');
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "options.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["options.mjs"] },
      },
      { op: "rename", module: "options.mjs", binding: "format", to: "jsonType" },
    ])
  );

  const { load } = await import(pathToFileURL(entry));
  const expected = (await load()).default;
  assert.deepEqual(expected, { marker: "json payload" });

  const out = path.join(tmp, "import-options");
  const result = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "options.mjs"]);
  copyFileSync(payload, path.join(out, "payload.json"));
  const emitted = path.join(out, "entry.mjs");
  assert.match(readFileSync(emitted, "utf8"), /type: jsonType/);
  const { load: loadEmitted } = await import(pathToFileURL(emitted));
  assert.deepEqual((await loadEmitted()).default, expected);
});
