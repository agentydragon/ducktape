// Lazy import cycles between moved modules, ordered by declared import lists
// (README § Import order). The linked schedule check decides every layout.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { runDebundle } from "../../check_move.mjs";

const fixtures = path.join(import.meta.dirname, "../../fixtures", "lazy_cycles");
const tmp = process.env.TEST_TMPDIR;

/** Run `operations` on fixture `name`'s entry; `operations` defaults to its `operations.json`. */
function split(name, run, operations, flags = []) {
  const entry = path.join(fixtures, name, "entry.mjs");
  const file = path.join(tmp, `${run}.json`);
  writeFileSync(
    file,
    JSON.stringify(operations ?? JSON.parse(readFileSync(path.join(fixtures, name, "operations.json"), "utf8")))
  );
  const out = path.join(tmp, run);
  const result = runDebundle([...flags, entry, file, out]);
  return { entry, out, status: result.status, verdict: JSON.parse(result.stdout) };
}

// Prints the log and the exports in a fresh process.
const observe = (file) =>
  execFileSync(
    process.execPath,
    ["--input-type=module", "-e", `const m = await import(${JSON.stringify(file)}); console.log(JSON.stringify(m));`],
    { encoding: "utf8" }
  );

function accepted(name, run, operations) {
  const { entry, out, status, verdict } = split(name, run, operations);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(observe(path.join(out, "entry.mjs")), observe(entry));
  return out;
}

function refused(name, run, operations, reason) {
  const { out, status, verdict } = split(name, run, operations);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.match(verdict.reason, reason);
  assert.equal(existsSync(out), false);
  return verdict.refusal;
}

const batch = (imports, moves) => [{ op: "batch", imports, moves }];
const move = (target, units, importOrder) => ({ source: "entry.mjs", target, units, importOrder });

// `a.mjs` and `b.mjs` read each other only inside arrows, and each records that it
// ran in the leaf `log.mjs`. The entry enters the cycle at `b.mjs`, whose first
// cycle import is `a.mjs`, so `a.mjs` runs first.
const twoModule = (entry, a) =>
  batch({ "entry.mjs": entry }, [
    move("log.mjs", [0], []),
    move("a.mjs", [1, 2], a),
    move("b.mjs", [3, 4], ["log.mjs", "a.mjs"]),
  ]);

test("a lazy two-module cycle runs in source order", async () => {
  const out = accepted("two_module", "two-module");
  const { log } = await import(path.join(out, "entry.mjs"));
  assert.deepEqual(log, ["a ready", "b ready"]);
  assert.match(
    readFileSync(path.join(out, "entry.mjs"), "utf8"),
    /import "\.\/b\.mjs";\s*import \{[^}]*\} from "\.\/a\.mjs"/
  );
  assert.match(readFileSync(path.join(out, "a.mjs"), "utf8"), /from "\.\/b\.mjs"/);
});

test("entering the cycle at a.mjs runs b.mjs first, which the schedule check refuses", () => {
  refused(
    "two_module",
    "two-module-entered-early",
    twoModule(["log.mjs", "a.mjs"], ["log.mjs", "b.mjs"]),
    /may change places|a different content/
  );
});

test("an earlier consumer chooses the cycle entry before the facade reaches its bare imports", async () => {
  // Both layouts put b before a in the facade. The result module reads only
  // isA, but needs a bare request for b first to preserve the two log writes.
  const viaResult = (requests) => {
    const [{ imports, moves }] = twoModule(["log.mjs", "result.mjs", "b.mjs", "a.mjs"], ["log.mjs", "b.mjs"]);
    return batch(imports, [...moves, move("result.mjs", [5], requests)]);
  };
  const out = accepted("two_module", "indirect", viaResult(["b.mjs", "a.mjs"]));
  const { log, result } = await import(path.join(out, "entry.mjs"));
  assert.deepEqual(log, ["a ready", "b ready"]);
  assert.equal(result, true);
  const { scheduleFailure } = refused(
    "two_module",
    "indirect-reversed",
    viaResult(["a.mjs", "b.mjs"]),
    /statement 2 of entry\.mjs and statement 4 of entry\.mjs may change places/
  );
  // Locate both effects in the source and in the candidate's reversed schedule.
  const { candidateOrder, original, candidate, units } = scheduleFailure;
  const source = readFileSync(path.join(fixtures, "two_module", "entry.mjs"), "utf8");
  assert.deepEqual(
    units
      .filter(({ id }) => id === original.unit || id === candidate.unit)
      .map((unit) => [source.slice(...unit.source.range), unit.candidate.module, unit.candidate.position]),
    [
      ['log.push("a ready");', "a.mjs", 4],
      ['log.push("b ready");', "b.mjs", 2],
    ]
  );
  // log.mjs already finished. Neither that sibling nor the facade's later
  // direct requests belong to the first-visit path through result.mjs.
  assert.deepEqual(
    candidateOrder.map(({ module, position, firstImporter }) => [module, position, firstImporter]),
    [
      ["b.mjs", 1, "a.mjs"],
      ["a.mjs", 2, "result.mjs"],
      ["result.mjs", 3, "entry.mjs"],
      ["entry.mjs", 4, null],
    ]
  );
  assert.deepEqual(candidateOrder[0].requests, [{ index: 1, module: "a.mjs" }]);
  assert.deepEqual(candidateOrder[2].requests, [
    { index: 0, module: "a.mjs" },
    { index: 1, module: "b.mjs" },
  ]);
  assert.deepEqual(
    candidateOrder[3].requests.map(({ index }) => index),
    [1, 2, 3]
  );
});

test("a declared list that omits a dependency is refused, never extended", () => {
  const refusal = refused(
    "two_module",
    "two-module-missing",
    twoModule(["log.mjs", "b.mjs", "a.mjs"], ["log.mjs"]),
    /a\.mjs: imports: missing b\.mjs \(read by units \[1\]\)/
  );
  assert.equal(refusal.scheduleFailure, undefined);
});

test("one move at a time, the first owner of the cycle needs a back edge into the entry", () => {
  const [{ moves }] = twoModule(["log.mjs", "b.mjs", "a.mjs"], ["log.mjs", "b.mjs"]);
  // Operation 1 peels the leaf `log.mjs`; operation 2 is the first cycle owner.
  const sequential = [
    { ...moves[0], imports: { "entry.mjs": ["log.mjs"] } },
    { ...moves[1], imports: { "entry.mjs": ["log.mjs", "a.mjs"] } },
    { ...moves[2], imports: { "entry.mjs": ["log.mjs", "b.mjs", "a.mjs"] } },
  ];
  refused("two_module", "two-module-sequential", sequential, /^operation 2: a\.mjs: imports: missing entry\.mjs/);
});

// Each owner reads the other while it initializes, so either order reads a binding in its TDZ.
for (const [run, entry, a, b] of [
  ["eager-a-first", ["b.mjs", "a.mjs"], ["b.mjs"], ["a.mjs"]],
  ["eager-b-first", ["a.mjs", "b.mjs"], ["b.mjs"], ["a.mjs"]],
]) {
  test(`an eager cycle is refused (${run})`, () => {
    refused(
      "eager",
      run,
      batch({ "entry.mjs": entry }, [move("a.mjs", [0, 2], a), move("b.mjs", [1], b)]),
      /may change places|a different content/
    );
  });
}

test("a top-level call into the cycle is accepted where its source order is kept", () => {
  accepted("init_call", "init-call");
});

// `a.mjs` first: `seen` calls `isA`, which calls `isB` before its declaration runs.
const initReversed = () =>
  batch({ "entry.mjs": ["b.mjs", "a.mjs"] }, [move("b.mjs", [0], ["a.mjs"]), move("a.mjs", [1, 2], ["b.mjs"])]);

test("a top-level call into the cycle ahead of its callee's declaration is refused", () => {
  refused("init_call", "init-call-reversed", initReversed(), /may change places|a different content/);
});

test("--max-import-depth refuses an output whose import chain is deeper, before publishing", () => {
  // The linker's stack holds entry.mjs, b.mjs and a.mjs at once.
  const deep = split("two_module", "depth-2", undefined, ["--max-import-depth", "2"]);
  assert.equal(deep.status, 1, JSON.stringify(deep.verdict));
  assert.match(deep.verdict.reason, /output import depth 3 exceeds --max-import-depth 2: entry\.mjs → b\.mjs → a\.mjs/);
  assert.equal(existsSync(deep.out), false);
  const enough = split("two_module", "depth-3", undefined, ["--max-import-depth", "3"]);
  assert.equal(enough.status, 0, JSON.stringify(enough.verdict));
});

test("--max-import-depth checks the final graph in annotated AST mode", () => {
  const fixture = path.join(fixtures, "two_module");
  const ast = path.join(tmp, "entry.json");
  writeFileSync(ast, JSON.stringify(parseModule(path.join(fixture, "entry.mjs"))));
  const check = (limit) => runDebundle(["--max-import-depth", limit, ast, path.join(fixture, "operations.json")]);
  const deep = check("2");
  assert.equal(deep.status, 1, deep.stdout + deep.stderr);
  assert.match(JSON.parse(deep.stdout).reason, /output import depth 3 exceeds --max-import-depth 2/);
  const enough = check("3");
  assert.equal(enough.status, 0, enough.stdout + enough.stderr);
  assert.equal(JSON.parse(enough.stdout).scope, "ast");
});
