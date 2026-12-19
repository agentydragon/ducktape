import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

function fixture(source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "receipt-"));
  function write(name, text) {
    const file = path.join(dir, name);
    writeFileSync(file, text);
    return file;
  }
  const entry = write("main.mjs", source);
  function run(status, flags, log) {
    const out = path.join(dir, log ? "raw" : "authored");
    const args = [...flags, entry];
    if (log) args.push(write("log.json", JSON.stringify(log)));
    const result = spawnSync(process.env.OPERATIONS, [...args, out], { encoding: "utf8" });
    assert.ifError(result.error);
    assert.equal(result.status, status, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    if (status === 1) {
      assert.equal(verdict.status, "rejected");
      assert.equal(existsSync(out), false);
      assert.equal(verdict.certificateStartup, undefined);
    }
    return { out, verdict };
  }
  function authored(status, owners, flags = [], options = ["--keep-going"]) {
    const modules = path.join(dir, "modules");
    mkdirSync(modules);
    for (const name of owners) {
      write(
        "modules/" + name + ".yaml",
        `members:
  - selector: {binding: {name: ${name}, kind: function_declaration}}
`
      );
    }
    const config = write(
      "spec.yaml",
      `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
${owners.length ? "import_order: {main: " + JSON.stringify(owners) + "}" : "chunk_imports: {main: [{chunk: dep}]}"}
`
    );
    return run(status, [
      ...options,
      "--spec-config",
      config,
      "--modules-root",
      modules,
      "--chunk",
      "main=main.mjs",
      ...flags,
    ]);
  }
  function replay({ verdict, out }) {
    const replayed = run(
      0,
      [],
      verdict.checks.map((c) => c.request)
    );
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

test("raw logs require each target and existing source order before checking a prefix", () => {
  const f = fixture("export const a = 1; export const b = 2;");
  const first = {
    source: "main.mjs",
    target: "a.mjs",
    units: [0],
    importOrder: [],
    imports: { "main.mjs": ["a.mjs"] },
  };
  const move = { source: "main.mjs", target: "b.mjs", units: [1] };
  for (const [request, reason] of [
    [{ ...move, imports: { "main.mjs": [] } }, /operation 2: .*main.mjs units \[1\].*missing importOrder for b.mjs/],
    [{ ...move, importOrder: [] }, /operation 2: .*missing imports\[main.mjs\]/],
    [{ op: "batch", moves: [{ ...move, importOrder: [] }], imports: {} }, /missing imports\[main.mjs\]/],
    [{ op: "phases", source: "main.mjs", phases: [{ target: "b.mjs", units: [1] }] }, /phase 1: .*missing importOrder/],
  ]) {
    const strict = f.run(1, [], [first, request]).verdict;
    assert.match(strict.reason, reason);
    const kept = f.run(1, ["--keep-going"], [first, request]).verdict;
    assert.equal(kept.reason, strict.reason);
    assert.deepEqual(kept.accepted, []);
  }
});

test("a non-entry move must also declare the entry's requests", () => {
  const f = fixture('import { a } from "./dep.mjs"; export { a };');
  f.write("dep.mjs", "export const a = 1;");
  const move = { source: "dep.mjs", target: "a.mjs", units: [0], importOrder: [], imports: { "dep.mjs": ["a.mjs"] } };
  const declared = { ...move, imports: { ...move.imports, "main.mjs": [] } };
  for (const flags of [[], ["--keep-going"]]) {
    const missing = f.run(1, flags, [move]).verdict;
    assert.match(missing.reason, /missing imports\[main.mjs\] for entry/);
    const empty = f.run(1, flags, [declared]).verdict;
    const refusal = flags.length ? empty.refused[0] : empty.refusal;
    assert.match(refusal.reason, /main.mjs: imports: missing dep.mjs/);
  }
});

test("a phase receipt preserves explicit empty target requests and the source order", () => {
  const f = fixture("const a = 1; export const b = a + 1;");
  const phases = {
    op: "phases",
    source: "main.mjs",
    phases: [{ target: "a.mjs", units: [0], importOrder: [] }],
    imports: { "main.mjs": ["a.mjs"] },
  };
  const { verdict } = f.run(0, [], [phases]);
  assert.deepEqual(verdict.checks[0].request, phases);
});

for (const flags of [[], ["--lower-all"]]) {
  test("startup failure retains the log and refuses publication " + flags, () => {
    const source = "const a = 1; const b = 2; typeof unknownHost; export {a,b};";
    const move = { source: "main.mjs", target: "numbers.mjs", units: [0], importOrder: [] };
    const imports = { "main.mjs": ["numbers.mjs"] };
    const request = { ...move, imports };
    const duplicate = { ...request, units: [1] };
    const { verdict } = fixture(source).run(1, [...flags, "--keep-going"], [request, duplicate]);
    assert.match(verdict.reason, /unknownHost/);
    assert.deepEqual(verdict.accepted, [1]);
    assert.deepEqual(
      verdict.refused.map((r) => [r.operation, r.request]),
      [[2, duplicate]]
    );
    assert.deepEqual(verdict.checks, [{ operation: 1, ids: [1], request: { op: "batch", moves: [move], imports } }]);
    const strict = fixture(source).run(1, flags, [request]);
    assert.match(strict.verdict.reason, /unknownHost/);
    assert.deepEqual(strict.verdict.checks, verdict.checks);
  });
}

for (const sequential of [true, false]) {
  test("one layout guarantee per checked transition; sequential=" + sequential, () => {
    const f = fixture(`
      function left(n) { return n === 0 ? 1 : right(n - 1); }
      function right(n) { return n === 0 ? 0 : left(n - 1); }
      function answer() { return right(5); }
      export {answer};`);
    const run = f.authored(0, ["left", "right", "answer"], sequential ? ["--sequential"] : []);
    assert.equal(run.verdict.renameMembers, true);
    const { accepted, checks, guarantees } = run.verdict;
    assert.deepEqual(accepted, [1, 2, 3]);
    assert.deepEqual(
      checks.map((c) => c.ids),
      sequential ? [[1, 2], [3]] : [[1, 2, 3]]
    );
    assert.deepEqual(
      guarantees.map(({ operation, level, coverage }) => [operation, level, coverage]),
      (sequential ? [1, 3] : [1]).map((id) => [id, "all-outcomes", "covered"])
    );
    f.replay(run);
  });
}

const loaderSource = `
    function loader() { return import("./main/loader.mjs"); }
    function usable() { return 10; }
    export { loader,usable };`;

test("batch refusal is final even with keep-going", () => {
  const run = fixture(loaderSource).authored(1, ["loader", "usable"]);
  const { batchCheck, batchRefusal, accepted } = run.verdict;
  assert.deepEqual(accepted, []);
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

test("explicit sequential mode can publish an independent owner", () => {
  const f = fixture(loaderSource);
  const run = f.authored(2, ["loader", "usable"], ["--sequential"]);
  const { accepted, refused, checks, moves, guarantees } = run.verdict;
  assert.equal(run.verdict.batchCheck, undefined);
  assert.deepEqual(
    refused.map((r) => [r.operation, r.request.owner]),
    [[1, "loader"]]
  );
  assert.deepEqual(accepted, [2]);
  assert.deepEqual(
    checks.map((c) => c.ids),
    [[2]]
  );
  assert.deepEqual(
    guarantees.map((g) => g.operation),
    [2]
  );
  assert.deepEqual(
    moves.map((m) => [m.id, m.owner]),
    [[2, "usable"]]
  );
  f.replay(run);
});

test("a rejected cycle cannot be split into singleton attempts", () => {
  const f = fixture(`
    function start() { return end(); }
    function middle(load) { return load ? import("./main/middle.mjs") : start; }
    function end() { return middle(false) === start; }
    export { start, middle, end };`);
  const run = f.authored(1, ["start", "middle", "end"], ["--sequential"]);
  assert.match(run.verdict.reason, /import cycle refused as one step/);
  assert.equal(run.verdict.checks, undefined);
});

for (const stop of [false, true]) {
  test("import-only evidence; stopped provider=" + stop, () => {
    const f = fixture('import {item} from "./dep.mjs"; export {item};');
    f.write("dep.mjs", (stop ? "typeof missingHost;" : "") + "export const item=4;");
    const { verdict } = f.authored(stop ? 1 : 0, [], ["--chunk", "dep=dep.mjs"]);
    assert.deepEqual(verdict.accepted, [1]);
    assert.deepEqual(
      verdict.guarantees.map((g) => g.coverage),
      ["not-applicable"]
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
  const { verdict } = f.authored(1, ["one", "two"], [], ["--renames=off"]);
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
