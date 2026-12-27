import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { debundle } from "../../check_move.mjs";

test("positional operation logs cannot publish even a valid single move", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "legacy-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "layout.json");
  writeFileSync(entry, "export const value = 1;");
  writeFileSync(
    log,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "value.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["value.mjs"] },
      },
    ])
  );
  const verdict = debundle([entry, log, path.join(root, "out")], 1);
  assert.match(verdict.reason, /--spec-config/);
  assert.equal(verdict.checks, undefined);
});

function fixture(source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "receipt-"));
  function write(name, text) {
    const file = path.join(dir, name);
    writeFileSync(file, text);
    return file;
  }
  const entry = write("main.mjs", source);
  function run(status, args, name = "authored") {
    const out = path.join(dir, name);
    const verdict = debundle([...args, entry, out], status);
    if (status === 1) {
      assert.equal(verdict.status, "rejected");
      assert.equal(existsSync(out), false);
      assert.equal(verdict.certificateStartup, undefined);
    }
    return { out, verdict, args };
  }
  function authored(status, requests, flags = [], options = ["--renames=on"]) {
    const owners = Object.keys(requests);
    const modules = path.join(dir, "modules");
    mkdirSync(modules);
    for (const name of owners) {
      write(
        "modules/" + name + ".yaml",
        `imports: ${JSON.stringify(requests[name].map((module) => ({ module })))}
members:
  - selector: {binding: {name: ${name}, kind: function_declaration}}
`
      );
    }
    const config = write(
      "spec.yaml",
      `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
chunks:
  main:
    unassigned_mode: {kind: inline_in_entry}
    import_order: ${JSON.stringify(owners)}
    imports: ${JSON.stringify(owners.length ? owners.map((module) => ({ module })) : [{ chunk: "dep" }])}
`
    );
    const args = [...options, "--spec-config", config, "--modules-root", modules, "--chunk", "main=main.mjs", ...flags];
    return run(status, args);
  }
  function replay({ args, out }) {
    const replayed = run(0, args, "replayed");
    const tree = (root) =>
      Object.fromEntries(
        readdirSync(root, { recursive: true, withFileTypes: true })
          .filter((d) => d.isFile())
          .map((d) => {
            const file = path.join(d.parentPath, d.name);
            return [path.relative(root, file), readFileSync(file, "utf8")];
          })
      );
    assert.deepEqual(tree(replayed.out), tree(out));
  }
  return { write, run, authored, replay };
}

test("one layout guarantee for the complete authored graph", () => {
  const f = fixture(`
      function left(n) { return n === 0 ? 1 : right(n - 1); }
      function right(n) { return n === 0 ? 0 : left(n - 1); }
      function answer() { return right(5); }
      export {answer};`);
  const run = f.authored(0, { left: ["right"], right: ["left"], answer: ["right"] }, []);
  assert.equal(run.verdict.renameMembers, true);
  const { checks, guarantees } = run.verdict;
  assert.deepEqual(
    checks.map((c) => c.ids),
    [[1, 2, 3]]
  );
  assert.deepEqual(guarantees, [{ operation: 1, coverage: "covered" }]);
  f.replay(run);
});

const loaderSource = `
    function loader() { return import("./main/loader.mjs"); }
    function usable() { return 10; }
    export { loader,usable };`;

test("batch refusal retains the complete request", () => {
  const run = fixture(loaderSource).authored(1, { loader: [], usable: [] });
  const { batchCheck, refusal: batchRefusal } = run.verdict;
  assert.equal(run.verdict.checks, undefined);
  assert.deepEqual(batchCheck.ids, [1, 2]);
  assert.deepEqual(
    batchRefusal.implicated.map((i) => run.verdict.batchMoves[i - 1].owner),
    ["loader"]
  );
  assert.deepEqual(
    batchRefusal.implicated.map((i) => batchCheck.request.moves[i - 1].target),
    ["main/loader.mjs"]
  );
});

test("a rejected cycle cannot be split into singleton attempts", () => {
  const f = fixture(`
    function start() { return end(); }
    function middle(load) { return load ? import("./main/middle.mjs") : start; }
    function end() { return middle(false) === start; }
    export { start, middle, end };`);
  const run = f.authored(1, { start: ["end"], middle: ["start"], end: ["middle", "start"] });
  assert.deepEqual(run.verdict.batchCheck.ids, [1, 2, 3]);
  assert.equal(run.verdict.checks, undefined);
});

for (const stop of [false, true]) {
  test("import-only evidence; stopped provider=" + stop, () => {
    const f = fixture('import {item} from "./dep.mjs"; export {item};');
    f.write("dep.mjs", (stop ? "typeof missingHost;" : "") + "export const item=4;");
    const { verdict } = f.authored(stop ? 1 : 0, {}, ["--chunk", "dep=dep.mjs"]);
    assert.deepEqual(verdict.checks[0].ids, [1]);
    assert.deepEqual(
      verdict.guarantees.map((g) => g.coverage),
      ["not_applicable"]
    );
    assert.deepEqual(
      verdict.checks.map((c) => c.request),
      [{ op: "batch", moves: [], imports: { "main.mjs": ["dep.mjs"] } }]
    );
    if (stop) assert.match(verdict.reason, /missingHost/);
  });
}

test("strict selector startup refusal keeps the complete atomic check", () => {
  const f = fixture(`
    function one() { return 1; }
    function two() { return one() + 1; }
    typeof unknownHost;
    export {two};`);
  const { verdict } = f.authored(1, { one: [], two: ["one"] }, [], ["--renames=off"]);
  assert.match(verdict.reason, /unknownHost/);
  assert.equal(verdict.renameMembers, false);
  assert.deepEqual(
    verdict.checks.map((c) => c.ids),
    [[1, 2]]
  );
  assert.deepEqual(
    verdict.checks[0].request.moves.map((m) => m.target),
    ["main/one.mjs", "main/two.mjs"]
  );
  assert.deepEqual(
    verdict.guarantees.map((g) => g.operation),
    [1]
  );
});
