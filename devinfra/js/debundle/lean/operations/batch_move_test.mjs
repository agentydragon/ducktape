// A batch is checked once, after its last move.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/batch_moves");
const entry = path.join(fixture, "entry.mjs");
const moves = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
const tmp = process.env.TEST_TMPDIR;

function split(name, operations, input = entry, flags = []) {
  const file = path.join(tmp, `${name}.json`);
  writeFileSync(file, JSON.stringify(operations));
  const out = path.join(tmp, name);
  const result = spawnSync(process.env.OPERATIONS, [...flags, input, file, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { out, status: result.status, verdict: JSON.parse(result.stdout) };
}

const tree = (dir) =>
  Object.fromEntries(readdirSync(dir).map((file) => [file, readFileSync(path.join(dir, file), "utf8")]));

// Prints the log and the exports in a fresh process.
const observe = (file) =>
  execFileSync(
    process.execPath,
    ["--input-type=module", "-e", `const m = await import(${JSON.stringify(file)}); console.log(JSON.stringify(m));`],
    { encoding: "utf8" }
  );

test("a batch publishes the same modules as its moves one at a time", () => {
  const batch = split("batch", [{ op: "batch", moves }], entry, ["--placement-only"]);
  assert.equal(batch.status, 0, JSON.stringify(batch.verdict));
  const sequential = split("sequential", moves, entry, ["--placement-only"]);
  assert.equal(sequential.status, 0, JSON.stringify(sequential.verdict));
  assert.deepEqual(tree(batch.out), tree(sequential.out));
  assert.deepEqual(Object.keys(tree(batch.out)).sort(), ["a.mjs", "b.mjs", "entry.mjs"]);
  assert.equal(observe(path.join(batch.out, "entry.mjs")), observe(entry));
});

test("only the successful occurrence of a repeated batch has a level in the final log", () => {
  const seed = { op: "batch", moves: [moves[0]] };
  const dependent = { op: "batch", moves: [moves[1]] };
  const effect = {
    op: "batch",
    moves: [{ source: "entry.mjs", target: "ready.mjs", units: [2], importOrder: ["b.mjs"] }],
  };
  const log = [dependent, seed, dependent, dependent, effect];
  const kept = split("retry-batch", log, entry, ["--placement-only", "--keep-going"]);
  assert.equal(kept.status, 2, JSON.stringify(kept.verdict));
  assert.deepEqual(kept.verdict.accepted, [2, 3, 5]);
  assert.deepEqual(
    kept.verdict.guarantees.map(({ operation }) => operation),
    [2, 3, 5]
  );
  const [early, stale] = kept.verdict.refused;
  assert.deepEqual([early.operation, stale.operation], [1, 4]);
  assert.deepEqual(early.request, dependent);
  assert.deepEqual(stale.request, dependent);
  assert.match(early.reason, /missing entry\.mjs/);
  assert.match(stale.reason, /target `b\.mjs` must be a new module/);
  const strict = split("retry-replay", [seed, dependent, effect], entry, ["--placement-only"]);
  assert.equal(strict.status, 0, JSON.stringify(strict.verdict));
  assert.deepEqual(tree(kept.out), tree(strict.out));
  assert.equal(observe(path.join(kept.out, "entry.mjs")), observe(entry));
});

test("a bare import in a declared batch is not an exact dependency of a standalone move", () => {
  const source = "ordered-entry.mjs";
  const input = path.join(tmp, source);
  writeFileSync(input, "const a = 1; const b = 2; export { a, b };");
  const moves = [
    { source, target: "first.mjs", units: [0], importOrder: [] },
    { source, target: "second.mjs", units: [1], importOrder: ["first.mjs"] },
  ];
  const standalone = split("exact-order", moves, input);
  assert.equal(standalone.status, 1, JSON.stringify(standalone.verdict));
  assert.match(standalone.verdict.reason, /dependency import order for `second.mjs` must list exactly \[\]/);
  assert.equal(existsSync(standalone.out), false);

  const batch = split("declared-order", [{ op: "batch", moves }], input);
  assert.equal(batch.status, 0, JSON.stringify(batch.verdict));
  assert.match(readFileSync(path.join(batch.out, "second.mjs"), "utf8"), /import ["']\.\/first\.mjs["']/);
  assert.equal(observe(path.join(batch.out, source)), observe(input));
});

test("a batch accepts moves whose intermediate layout is refused", () => {
  // Alone, `b` must import `a` from the entry, which would gain an export.
  const reversed = [{ ...moves[1], importOrder: ["entry.mjs"] }, moves[0]];
  const sequential = split("reversed-sequential", reversed);
  assert.equal(sequential.status, 1);
  assert.equal(sequential.verdict.refusal.operation, 1);
  // In a batch, `b` declares its imports in the final layout: `a.mjs`, which the next move creates.
  const batch = split("reversed-batch", [{ op: "batch", moves: [moves[1], moves[0]] }], entry, ["--placement-only"]);
  assert.equal(batch.status, 0, JSON.stringify(batch.verdict));
  assert.equal(observe(path.join(batch.out, "entry.mjs")), observe(entry));
});

test("a refused batch implicates the move that runs an effect early, and publishes nothing", () => {
  const early = { source: "entry.mjs", target: "late.mjs", units: [3] };
  const { out, status, verdict } = split("refused", [{ op: "batch", moves: [...moves, early] }]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.refusal.operation, 1);
  assert.deepEqual(verdict.refusal.implicated, [3]);
  assert.equal(existsSync(out), false);
});

test("a refused effect order leaves the earlier batch available to a corrected batch", () => {
  const prefix = { op: "batch", moves };
  const effects = (order) => ({
    op: "batch",
    moves: [
      { source: "entry.mjs", target: "ready.mjs", units: [2], importOrder: ["b.mjs"] },
      { source: "entry.mjs", target: "late.mjs", units: [3], importOrder: [] },
    ],
    imports: { "entry.mjs": ["b.mjs", ...order] },
  });
  const early = effects(["late.mjs", "ready.mjs"]);
  const ordered = effects(["ready.mjs", "late.mjs"]);
  const kept = split("keep-batches", [prefix, early, ordered], entry, ["--placement-only", "--keep-going"]);
  assert.equal(kept.status, 2, JSON.stringify(kept.verdict));
  assert.deepEqual(kept.verdict.accepted, [1, 3]);
  assert.deepEqual(
    kept.verdict.guarantees.map(({ operation, level }) => [operation, level]),
    [
      [1, "all-outcomes"],
      [3, "all-outcomes"],
    ]
  );
  const [failure] = kept.verdict.refused;
  assert.equal(failure.operation, 2);
  assert.deepEqual(failure.request, early);
  assert.deepEqual(
    failure.scheduleFailure.movedUnits.map(({ id }) => id),
    [3]
  );
  assert.deepEqual(
    failure.scheduleFailure.crossedUnits.map(({ id }) => id),
    [2]
  );
  const strict = split("ordered-batches", [prefix, ordered], entry, ["--placement-only"]);
  assert.equal(strict.status, 0, JSON.stringify(strict.verdict));
  assert.deepEqual(tree(kept.out), tree(strict.out));
  assert.equal(observe(path.join(kept.out, "entry.mjs")), observe(entry));
});

test("a batch move that cannot be planned is implicated by position", () => {
  const stale = { source: "entry.mjs", target: "again.mjs", units: [0] };
  const { status, verdict } = split("stale", [{ op: "batch", moves: [...moves, stale] }]);
  assert.equal(status, 1);
  assert.equal(verdict.refusal.operation, 1);
  assert.deepEqual(verdict.refusal.implicated, [3]);
});

test("startup phases infer both binding imports and effect-only predecessors", () => {
  const phases = [
    { target: "data.mjs", units: [0, 1] },
    { target: "ready.mjs", units: [2] },
    { target: "late.mjs", units: [3] },
  ];
  const { out, status, verdict } = split("phases", [{ op: "phases", source: "entry.mjs", phases }], entry, [
    "--placement-only",
  ]);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(observe(path.join(out, "entry.mjs")), observe(entry));
  assert.match(readFileSync(path.join(out, "late.mjs"), "utf8"), /import ["']\.\/ready\.mjs["']/);

  const reversed = split("reversed-phases", [
    {
      op: "phases",
      source: "entry.mjs",
      phases: [phases[0], phases[2], phases[1]],
    },
  ]);
  assert.equal(reversed.status, 1);
  assert.match(reversed.verdict.reason, /startup order.*entry\.mjs unit 2.*entry\.mjs unit 3/);
  assert.equal(existsSync(reversed.out), false);
});

test("extracting a reader before its provider leaves the reader's phase missing an import", () => {
  const source = "pipeline.mjs";
  const input = path.join(tmp, source);
  writeFileSync(
    input,
    "const seed = 7; const offset = 1; const value = seed * 6; export const result = value + offset;"
  );
  const setup = { source, target: "data.mjs", units: [0, 1] };
  const reader = { op: "phases", source, phases: [{ target: "reader.mjs", units: [2] }] };
  const provider = { op: "phases", source: "data.mjs", phases: [{ target: "seed.mjs", units: [0] }] };

  // Both extractions work from the same layout. Moving seed first lets the
  // reader infer its final provider while offset keeps data.mjs live.
  function accepted(name, ...steps) {
    const { out, status, verdict } = split(name, [setup, ...steps], input);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(observe(path.join(out, source)), observe(input));
    return out;
  }
  accepted("provider-only", provider);
  const alone = accepted("reader-only", reader);
  assert.match(readFileSync(path.join(alone, "reader.mjs"), "utf8"), /from "\.\/data\.mjs"/);
  const both = accepted("provider-first", provider, reader);
  assert.match(readFileSync(path.join(both, "reader.mjs"), "utf8"), /from "\.\/seed\.mjs"/);

  // The later phase cannot silently extend the earlier reader's import list.
  const { out, status, verdict } = split("reader-first", [setup, reader, provider], input);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.refusal.operation, 3);
  assert.equal(verdict.refusal.reason, "reader.mjs: imports: missing seed.mjs (read by units [2])");
  assert.equal(existsSync(out), false);
});

test("a phase preserves the current order even for otherwise exchangeable literals", () => {
  const input = path.join(tmp, "literals.mjs");
  writeFileSync(input, "const a = 1; const b = 2; export const sum = a + b;");
  const move = { source: "literals.mjs", target: "second.mjs", units: [1] };
  const ordinary = split("ordinary-literals", [move], input);
  assert.equal(ordinary.status, 0, JSON.stringify(ordinary.verdict));
  const fixed = split(
    "phase-literals",
    [{ op: "phases", source: move.source, phases: [{ target: move.target, units: move.units }] }],
    input
  );
  assert.equal(fixed.status, 1);
  assert.match(fixed.verdict.reason, /expected literals\.mjs unit 0, found literals\.mjs unit 1/);
  assert.equal(existsSync(fixed.out), false);

  // A preceding operation already moved b. The phase keeps that accepted
  // order while extracting a and leaving the public sum in the entry.
  const next = split(
    "phase-after-move",
    [
      move,
      {
        op: "phases",
        source: move.source,
        phases: [{ target: "first.mjs", units: [0] }],
      },
    ],
    input
  );
  assert.equal(next.status, 0, JSON.stringify(next.verdict));
  assert.equal(observe(path.join(next.out, "literals.mjs")), observe(input));
});

test("startup continuations preserve static callers' request order and the retained module URL", () => {
  const dir = path.join(tmp, "retained-interval-source");
  mkdirSync(dir);
  const input = path.join(dir, "entry.mjs");
  writeFileSync(
    input,
    `import { order } from "./before.mjs";
import { here } from "./source.mjs";
import "./after.mjs";
import { second } from "./second-caller.mjs";
export { here, order, second };
`
  );
  writeFileSync(path.join(dir, "before.mjs"), 'export const order = ["before"];');
  writeFileSync(
    path.join(dir, "source.mjs"),
    `import { order } from "./before.mjs";
order.push("prefix");
const here = import.meta.url;
order.push("continuation one");
order.push("continuation two");
export { here };
`
  );
  writeFileSync(path.join(dir, "after.mjs"), 'import { order } from "./before.mjs"; order.push("after");');
  writeFileSync(
    path.join(dir, "second-caller.mjs"),
    'import { here } from "./source.mjs"; export const second = here;'
  );

  const plan = {
    op: "phases",
    source: "source.mjs",
    phases: [
      { target: "prefix.mjs", units: [1] },
      { target: "continue-one.mjs", units: [3] },
      { target: "continue-two.mjs", units: [4] },
    ],
  };
  // The reference world stops at the top-level URL read. Node evaluates the real module URLs.
  const { out, status, verdict } = split("retained-interval-output", [plan], input, [
    "--placement-only",
    "--lower-all",
  ]);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.guarantee, "all-outcomes");
  for (const root of [dir, out]) {
    const here = pathToFileURL(path.join(root, "source.mjs")).href;
    assert.deepEqual(JSON.parse(observe(path.join(root, "entry.mjs"))), {
      here,
      order: ["before", "prefix", "continuation one", "continuation two", "after"],
      second: here,
    });
    assert.deepEqual(JSON.parse(observe(path.join(root, "source.mjs"))), { here });
  }

  const emitted = tree(out);
  assert.match(
    emitted["entry.mjs"],
    /before\.mjs["'][\s\S]*continue-two\.mjs["'][\s\S]*source\.mjs["'][\s\S]*after\.mjs["']/
  );
  assert.match(
    emitted["second-caller.mjs"],
    /continue-two\.mjs["'][\s\S]*import\s*\{\s*here\s*\}\s*from\s*["']\.\/source\.mjs/
  );
  assert.match(emitted["source.mjs"], /import\.meta\.url/);

  const reversed = split(
    "retained-interval-reversed",
    [{ ...plan, phases: [plan.phases[0], plan.phases[2], plan.phases[1]] }],
    input,
    ["--lower-all"]
  );
  assert.equal(reversed.status, 1, JSON.stringify(reversed.verdict));
  assert.match(reversed.verdict.reason, /startup order.*source\.mjs unit 3.*source\.mjs unit 4/);
  assert.equal(existsSync(reversed.out), false);
});

test("a retained startup interval cannot use the graph entry as the source", () => {
  const input = path.join(tmp, "retained-entry.mjs");
  writeFileSync(input, "const first = 1; const second = 2; export { first, second };");
  const { out, status, verdict } = split(
    "retained-entry-output",
    [
      {
        op: "phases",
        source: "retained-entry.mjs",
        phases: [{ target: "retained-entry-continuation.mjs", units: [1] }],
      },
    ],
    input
  );
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.match(
    verdict.reason,
    /startup order at position 0: expected retained-entry\.mjs unit 0, found retained-entry\.mjs unit 1/
  );
  assert.equal(existsSync(out), false);
});
