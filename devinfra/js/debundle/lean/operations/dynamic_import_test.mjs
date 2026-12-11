import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/dynamic_import");
const tmp = process.env.TEST_TMPDIR;

// Lazily load the module that imports the entry, mutate a live binding, then
// observe it from both sides.
const probe = `
const entry = await import(process.argv[1]);
const lazy = await entry.load();
const first = lazy.view();
entry.bump();
const second = lazy.view();
console.log(JSON.stringify({
  here: entry.here,
  limit: entry.limit,
  counters: [first.counter, second.counter, entry.counter],
  sameTable: second.table === entry.table,
  sameBump: second.bump === entry.bump,
  sameNamespace: (await entry.loadNamed("./lazy.mjs")) === lazy,
  described: await entry.describe("x"),
  missing: await entry.loadNamed("./missing.mjs").then(() => "loaded", (error) => error.code),
}));
`;

function observe(tree) {
  return execFileSync(
    process.execPath,
    ["--input-type=module", "-e", probe, pathToFileURL(path.join(tree, "entry.mjs"))],
    {
      encoding: "utf8",
    }
  );
}

function split(operations, out) {
  return spawnSync(
    process.env.OPERATIONS,
    ["--url-keyed-module-map", path.join(fixture, "entry.mjs"), operations, out],
    {
      encoding: "utf8",
    }
  );
}

test("move units around pinned import() and import.meta units; the lazy module sees the same live bindings", () => {
  const out = path.join(tmp, "split");
  const result = split(path.join(fixture, "operations.json"), out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), [
    "entry.mjs",
    "limit.mjs",
    "shared.mjs",
    "state.mjs",
    "table.mjs",
  ]);
  assert.equal(existsSync(path.join(out, "lazy.mjs")), false);
  // The deployment serves the lazy module beside the output, unchanged.
  copyFileSync(path.join(fixture, "lazy.mjs"), path.join(out, "lazy.mjs"));
  const original = observe(fixture);
  assert.equal(
    original,
    "entry hello 3 entry.mjs 9\nlazy 0\n" +
      JSON.stringify({
        here: "entry.mjs",
        limit: 9,
        counters: [0, 1, 1],
        sameTable: true,
        sameBump: true,
        sameNamespace: true,
        described: "3:1:x",
        missing: "ERR_MODULE_NOT_FOUND",
      }) +
      "\n"
  );
  assert.equal(observe(out), original);
});

test("move the lazy loader and the async function that awaits import() into another directory", () => {
  const operations = path.join(tmp, "loaders.json");
  writeFileSync(
    operations,
    JSON.stringify([
      ...JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8")),
      { source: "entry.mjs", target: "loaders/load.mjs", units: [4, 5] },
    ])
  );
  const out = path.join(tmp, "loaders");
  const result = split(operations, out);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), [
    "entry.mjs",
    "limit.mjs",
    "loaders/load.mjs",
    "shared.mjs",
    "state.mjs",
    "table.mjs",
  ]);
  // Both requests name the lazy module from the new directory, inside their verbatim callables.
  const loaders = readFileSync(path.join(out, "loaders/load.mjs"), "utf8");
  assert.equal(loaders.match(/import\("\.\.\/lazy\.mjs"\)/g)?.length, 2, loaders);
  assert.doesNotMatch(loaders, /"\.\/lazy\.mjs"/);
  copyFileSync(path.join(fixture, "lazy.mjs"), path.join(out, "lazy.mjs"));
  assert.equal(observe(out), observe(fixture));
});

for (const [name, move, refusal] of [
  ["computed loader", { units: [6] }, /unit 6 uses import\(\) or import\.meta and must stay/],
  ["import.meta.url reader", { units: [7] }, /unit 7 uses import\(\) or import\.meta and must stay/],
  ["move into an existing lazy target", { units: [3], target: "lazy.mjs" }, /`lazy.mjs` already exists/],
]) {
  test(`refuse ${name} before publication`, () => {
    const operations = path.join(tmp, `${name}.json`);
    writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "moved.mjs", ...move }]));
    const out = path.join(tmp, `refused-${name}`);
    const result = split(operations, out);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(JSON.parse(result.stdout).reason, refusal);
    assert.equal(existsSync(out), false);
  });
}

test("a same-directory move keeps literal spelling; a necessary rebase changes callable source", async () => {
  const root = mkdtempSync(path.join(tmp, "literal-spelling-"));
  const entry = path.join(root, "entry.mjs");
  const ops = path.join(root, "ops.json");
  writeFileSync(
    entry,
    readFileSync(path.join(fixture, "entry.mjs"), "utf8").replaceAll('"./lazy.mjs"', "'././lazy.mjs'")
  );
  copyFileSync(path.join(fixture, "shared.mjs"), path.join(root, "shared.mjs"));
  copyFileSync(path.join(fixture, "lazy.mjs"), path.join(root, "lazy.mjs"));
  const moves = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  const original = (await import(entry)).load;
  for (const [target, label, strict] of [
    ["worker.mjs", "preserved", true],
    ["sub/worker.mjs", "changed", false],
    ["sub/worker.mjs", "refused", true],
  ]) {
    const out = path.join(root, label);
    writeFileSync(ops, JSON.stringify([...moves, { source: "entry.mjs", target, units: [4, 5] }]));
    const run = spawnSync(
      process.env.OPERATIONS,
      ["--url-keyed-module-map", ...(strict ? ["--require-callable-source"] : []), entry, ops, out],
      {
        encoding: "utf8",
      }
    );
    if (label === "refused") {
      assert.equal(run.status, 1, run.stdout + run.stderr);
      assert.match(
        JSON.parse(run.stdout).reason,
        /entry.mjs .*unit 4 in sub\/worker.mjs.*callable source text changed/
      );
      assert.equal(existsSync(out), false);
      continue;
    }
    assert.equal(run.status, 0, run.stdout + run.stderr);
    copyFileSync(path.join(root, "lazy.mjs"), path.join(out, "lazy.mjs"));
    const reread = (await import(path.join(out, "entry.mjs"))).load;
    assert.equal(reread.name, original.name);
    assert.equal(Function.prototype.toString.call(reread) === Function.prototype.toString.call(original), strict);
    assert.equal((await reread()).view().counter, (await original()).view().counter);
  }
});

test("same-directory literal import keeps callable source but moves the physical loader context", async () => {
  const root = mkdtempSync(path.join(tmp, "physical-location-"));
  const entry = path.join(root, "entry.mjs");
  const ops = path.join(root, "ops.json");
  writeFileSync(
    entry,
    [
      "function register(fn) { return physicalHost.register(fn); }",
      "const state = { request: true };",
      'const loader = () => state.request && import("./lazy.mjs");',
      "const answer = register(loader);",
      "state.request = true;",
      "export const load = answer;",
    ].join("\n")
  );
  globalThis.physicalHost = { register: (fn) => fn };
  writeFileSync(path.join(root, "lazy.mjs"), "export const value = 19;\n");
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units: [0, 1, 2, 3] }]));
  const preview = path.join(root, "preview");
  const run = (flags, out) => spawnSync(process.env.OPERATIONS, [...flags, entry, ops, out], { encoding: "utf8" });
  const shown = run(["--url-keyed-module-map", "--require-callable-source"], preview);
  assert.equal(shown.status, 0, shown.stdout + shown.stderr);
  copyFileSync(path.join(root, "lazy.mjs"), path.join(preview, "lazy.mjs"));
  const before = (await import(entry)).load;
  const after = (await import(path.join(preview, "entry.mjs"))).load;
  assert.equal(Function.prototype.toString.call(before), Function.prototype.toString.call(after));
  assert.equal((await before()).value, (await after()).value);
  const output = path.join(root, "structural");
  const checked = run([], output);
  assert.equal(checked.status, 1, checked.stdout + checked.stderr);
  assert.match(JSON.parse(checked.stdout).reason, /entry.mjs.*unit 2 in worker.mjs.*location context differs/);
  assert.equal(existsSync(output), false);
});

test("physical display readback checks both conditional import roles and their canonical request tokens", () => {
  function stage(home, first, second, tag, extra = "") {
    const root = mkdtempSync(path.join(tmp, "import-role-"));
    mkdirSync(path.join(root, "deep"));
    for (const name of ["first", "second"]) {
      writeFileSync(path.join(root, name + ".mjs"), `export default "${name}";`);
      writeFileSync(path.join(root, "deep", name + ".mjs"), `export default "other-${name}";`);
    }
    if (home !== "entry.mjs")
      writeFileSync(
        path.join(root, "entry.mjs"),
        `import { chosen as fromWorker } from "./${home}"; export { fromWorker as chosen };`
      );
    writeFileSync(
      path.join(root, home),
      `export const chosen = { tag: "${tag}", job: globalThis.chooseBranch ? import(${first}) : import(${second})${extra} };`
    );
    return root;
  }
  function observeBoth(root) {
    const program = `
      globalThis.chooseBranch = process.argv[2] === "true";
      const ns = await import(process.argv[1]);
      console.log(JSON.stringify([ns.chosen.tag, (await ns.chosen.job).default]));
    `;
    return [true, false].map((flag) =>
      JSON.parse(
        execFileSync(
          process.execPath,
          ["--input-type=module", "-e", program, pathToFileURL(path.join(root, "entry.mjs")).href, String(flag)],
          { encoding: "utf8" }
        )
      )
    );
  }
  const tag = "./first.mjs";
  const original = stage("entry.mjs", '"./first.mjs"', '"./second.mjs"', tag);
  const stable = [
    [tag, "first"],
    [tag, "second"],
  ];
  assert.deepEqual(observeBoth(original), stable);
  for (const [label, home, first, second, labelValue, extra, expected, refusal] of [
    ["required canonical edits", "deep/worker.mjs", '"../first.mjs"', '"../second.mjs"', tag, "", stable],
    ["unchanged and still correct", "entry.mjs", '"./first.mjs"', '"./second.mjs"', tag, "", stable],
    [
      "unchanged but now wrong",
      "deep/worker.mjs",
      '"./first.mjs"',
      '"../second.mjs"',
      tag,
      "",
      [
        [tag, "other-first"],
        [tag, "second"],
      ],
      /targets differ/,
    ],
    [
      "same target unnecessary edit",
      "entry.mjs",
      '"././first.mjs"',
      '"./second.mjs"',
      tag,
      "",
      stable,
      /unnecessary or noncanonical/,
    ],
    [
      "same target noncanonical path",
      "deep/worker.mjs",
      '".././first.mjs"',
      '"../second.mjs"',
      tag,
      "",
      stable,
      /unnecessary or noncanonical/,
    ],
    [
      "same target noncanonical token",
      "deep/worker.mjs",
      "'../first.mjs'",
      '"../second.mjs"',
      tag,
      "",
      stable,
      /unnecessary or noncanonical/,
    ],
    [
      "swapped branch targets",
      "deep/worker.mjs",
      '"../second.mjs"',
      '"../first.mjs"',
      tag,
      "",
      [
        [tag, "second"],
        [tag, "first"],
      ],
      /targets differ/,
    ],
    [
      "new import position",
      "deep/worker.mjs",
      '"../first.mjs"',
      '"../second.mjs"',
      tag,
      ', "extra": import("../first.mjs")',
      stable,
      /positions or resolved targets/,
    ],
    [
      "ordinary string edited",
      "deep/worker.mjs",
      '"../first.mjs"',
      '"../second.mjs"',
      "../first.mjs",
      "",
      [
        ["../first.mjs", "first"],
        ["../first.mjs", "second"],
      ],
      /executable syntax/,
    ],
  ]) {
    const candidate = stage(home, first, second, labelValue, extra);
    assert.deepEqual(observeBoth(candidate), expected, label);
    const result = spawnSync(process.env.IMPORT_SYNTAX_PROBE, ["--physical-import-syntax", original, candidate, home], {
      encoding: "utf8",
    });
    assert.ifError(result.error);
    assert.equal(result.status, refusal ? 1 : 0, label + ": " + result.stderr);
    if (refusal) assert.match(result.stderr, refusal);
  }
});
