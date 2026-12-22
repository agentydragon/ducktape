// A batch is checked once, after its last move.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/batch_moves");
const entry = path.join(fixture, "entry.mjs");
const sequentialMoves = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
// Standalone requests carry existing-module rows. Children describe only their targets.
const [a, b] = sequentialMoves;
const moves = [
  { source: a.source, target: a.target, units: a.units, importOrder: [] },
  { source: b.source, target: b.target, units: b.units, importOrder: ["a.mjs"] },
];
const finalImports = { "entry.mjs": ["b.mjs"] };
const tmp = process.env.TEST_TMPDIR;

function split(name, operations, input = entry, flags = []) {
  const file = path.join(tmp, `${name}.json`);
  writeFileSync(file, JSON.stringify(operations));
  const out = path.join(tmp, name);
  const result = spawnSync(process.env.OPERATIONS, [...flags, input, file, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  const verdict = JSON.parse(result.stdout);
  if (result.status === 1) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
  return { out, status: result.status, verdict };
}

for (const [name, target, statement] of [
  ["two-let", "block.mjs", "{ let a = 1; let b = 2; }"],
  ["mixed", "block.mjs", "{ let a = 1; 0; }"],
  ["loop", "loop.mjs", "for (let a = 1; false; ) {}"],
]) {
  test(`publish the ${name} statement before an inert export`, () => {
    const dir = path.join(tmp, `${name}-source`);
    mkdirSync(dir);
    const input = path.join(dir, "entry.mjs");
    writeFileSync(input, `export var idle; ${statement}`);
    const request = {
      op: "batch",
      moves: [{ source: "entry.mjs", target, units: [1], importOrder: [] }],
      imports: { "entry.mjs": [target] },
    };
    const { out, status, verdict } = split(`${name}-output`, [request], input);
    assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict));
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(readdirSync(out).sort(), ["entry.mjs", target].sort());
    const compact = (text) => text.replace(/\s+/g, "");
    assert.ok(compact(readFileSync(path.join(out, target), "utf8")).includes(compact(statement)));
  });
}

const tree = (dir) =>
  Object.fromEntries(readdirSync(dir).map((file) => [file, readFileSync(path.join(dir, file), "utf8")]));

// Run each entry in a fresh module cache. Include the public names since
// JSON.stringify alone drops the export whose value is undefined.
const observe = (file) =>
  execFileSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `
      const api = await import(process.argv[1]);
      console.log(JSON.stringify(Object.keys(api)), JSON.stringify(api));
    `,
      file,
    ],
    { encoding: "utf8" }
  );

function certified(name, operations, input = entry, flags = []) {
  const run = split(name, operations, input, flags);
  const { verdict, out } = run;
  assert.equal(run.status, flags.includes("--keep-going") ? 2 : 0, JSON.stringify(verdict));
  assert.equal(verdict.status, run.status === 2 ? "partial" : "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const original = observe(input);
  if (input === entry) {
    assert.equal(original, '["late","result","trace"] {"result":42,"trace":"ready 42, late"}\n');
  }
  assert.equal(observe(path.join(out, path.basename(input))), original);
  return run;
}

test("all-outcomes equivalence cannot certify a batch with an unanswered binding", () => {
  const input = path.join(tmp, "entry.mjs");
  writeFileSync(input, "const a = 7; const b = a * 6; export const result = b + offset;");
  const { status, verdict } = split("missing-offset", [{ op: "batch", moves, imports: finalImports }], input);
  assert.equal(status, 1);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.cause, "reference-world");
  assert.deepEqual(verdict.reference.unansweredHostRef, { kind: "binding", name: "offset" });
});

test("a batch publishes the same modules as its moves one at a time", () => {
  const batch = certified("batch", [
    { op: "batch", moves: [{ op: "move", ...moves[0] }, moves[1]], imports: finalImports },
  ]);
  const sequential = certified("sequential", sequentialMoves);
  assert.deepEqual(tree(batch.out), tree(sequential.out));
  assert.deepEqual(Object.keys(tree(batch.out)).sort(), ["a.mjs", "b.mjs", "entry.mjs"]);
});

test("a malformed request invalidates the whole log, even with a valid prefix and --keep-going", () => {
  const [first, second] = sequentialMoves;
  const ready = { target: "ready.mjs", units: [2], importOrder: ["b.mjs"] };
  const batch = { op: "batch", moves: [moves[1]], imports: finalImports };
  const data = { target: second.target, units: second.units, importOrder: ["a.mjs"] };
  const phases = {
    op: "phases",
    source: second.source,
    phases: [data, ready],
    imports: { "entry.mjs": ["b.mjs", "ready.mjs"] },
  };
  for (const [name, request, error] of [
    ["typo", { ...second, importOder: [] }, /importOder/],
    ["move", { ...second, op: "move", moves: [] }, /moves/],
    ["null-order", { ...second, importOrder: null }, /importOrder/],
    ["bad-import", { ...second, imports: { "entry.mjs": [null] } }, /imports.*entry\.mjs/],
    ["batch", { ...batch, importOrder: [] }, /importOrder/],
    ["child", { ...batch, moves: [moves[1], { ...ready, source: second.source, untis: [3] }] }, /move 2: .*untis/],
    ["child-op", { ...batch, moves: [{ ...moves[1], op: "rename" }] }, /move 1: .*only moves/],
    ["phases", { ...phases, imports: [] }, /imports|object/],
    ["phase", { ...phases, phases: [data, { ...ready, source: "other.mjs" }] }, /phase 2: .*source/],
    ["rename", { op: "rename", module: first.target, binding: "a", to: "x", units: [0] }, /units/],
  ]) {
    const { status, verdict } = split("malformed-" + name, [first, request], entry, ["--keep-going"]);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, /^operation 2: /);
    assert.match(verdict.reason, error);
    assert.deepEqual(verdict.accepted, []);
    assert.deepEqual(verdict.refused, []);
    assert.equal(verdict.reference, undefined);
    assert.equal(verdict.guarantee, undefined);
  }
});

test("extracting from an existing target must declare its new dependency", () => {
  const pair = {
    source: "entry.mjs",
    target: "pair.mjs",
    units: [0, 1],
    importOrder: [],
    imports: { "entry.mjs": ["pair.mjs"] },
  };
  const extract = {
    source: pair.target,
    target: "a.mjs",
    units: [0],
    importOrder: [],
    imports: { "entry.mjs": ["pair.mjs"], "pair.mjs": ["a.mjs"] },
  };
  certified("declared-import", [pair, extract]);
  const { status, verdict } = split("missing-import", [
    pair,
    { ...extract, imports: { "entry.mjs": ["pair.mjs"], "pair.mjs": [] } },
  ]);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.refusal.operation, 2);
  assert.match(verdict.refusal.reason, /pair\.mjs: imports: missing a\.mjs/);
});

test("moving a statement twice preserves its original ordinal and bindings", () => {
  const source = "interleaved.mjs";
  const input = path.join(tmp, source);
  writeFileSync(input, "const a = 7; const b = 7; const c = 7; export const result = a + b + c;");
  const first = {
    op: "batch",
    moves: [{ source, target: "pair.mjs", units: [0, 2], importOrder: [] }],
    imports: { [source]: ["pair.mjs"] },
  };
  const forward = {
    source: "pair.mjs",
    target: "last.mjs",
    units: [2],
    importOrder: [],
    imports: { "pair.mjs": [], [source]: ["pair.mjs", "last.mjs"] },
  };
  const wrong = { ...forward, units: [1] };
  const refused = split("compact-ordinal", [first, wrong], input);
  assert.equal(refused.status, 1, JSON.stringify(refused.verdict));
  assert.match(refused.verdict.reason, /source unit 1 belongs to `interleaved\.mjs`/);

  const accepted = certified("forward-original", [first, forward], input);
  const files = tree(accepted.out);
  for (const [name, binding] of [
    [source, "b"],
    ["pair.mjs", "a"],
    ["last.mjs", "c"],
  ]) {
    assert.deepEqual(
      [...files[name].matchAll(/const ([abc])\b/g)].map((match) => match[1]),
      [binding]
    );
  }
});

test("one declared batch forwards an original ordinal through a newly created owner", () => {
  const source = "forward.mjs";
  const input = path.join(tmp, source);
  writeFileSync(input, "const a = 7; const b = 8; const c = 9; export const result = a + b + c;");
  const pair = { source, target: "pair.mjs", units: [0, 2], importOrder: [] };
  const last = { source: pair.target, target: "last.mjs", units: [2], importOrder: [] };
  const batch = (next, order) => [{ op: "batch", moves: [pair, next], imports: { [source]: order } }];
  const order = [pair.target, last.target];
  const { out } = certified("forward-batch", batch(last, order), input);
  assert.match(readFileSync(path.join(out, last.target), "utf8"), /const c\s*=/);
  for (const [name, next, reason] of [
    ["old-owner", { ...last, source }, /source unit 2 belongs to `pair\.mjs`/],
    ["compact-id", { ...last, units: [1] }, /source unit 1 belongs to `forward\.mjs`/],
    ["duplicate-target", { ...last, target: pair.target }, /target `pair\.mjs` must be a new module/],
  ]) {
    const { status, verdict } = split(name, batch(next, order), input);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.deepEqual(verdict.refusal.implicated, [2]);
    assert.match(verdict.refusal.reason, reason);
  }
  const missing = split("forward-missing", batch(last, [pair.target]), input);
  assert.equal(missing.status, 1, JSON.stringify(missing.verdict));
  assert.match(missing.verdict.refusal.reason, /forward\.mjs: imports: missing last\.mjs \(read by units \[3\]\)/);
});

test("a malformed selection is diagnosed before constructing the final declared layout", () => {
  const source = "selection.mjs";
  const input = path.join(tmp, source);
  writeFileSync(input, "let n = 0; function write() { n = 1; } export { n, write };");
  const cell = { source, target: "cell.mjs", units: [0], importOrder: [] };
  // Moving just the cell leaves an invalid imported assignment in the source.
  // That transient layout is not the input to the next selection.
  const invalid = { source, target: "writer.mjs", units: [0], importOrder: [] };
  const { status, verdict } = split(
    "selection-priority",
    [{ op: "batch", moves: [cell, invalid], imports: { [source]: ["cell.mjs", "writer.mjs"] } }],
    input
  );
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.deepEqual(verdict.refusal.implicated, [2]);
  assert.match(verdict.refusal.reason, /move 2: source unit 0 belongs to `cell\.mjs`/);
});

test("only the successful occurrence of a repeated batch has a level in the final log", () => {
  const seed = { op: "batch", moves: [moves[0]], imports: { "entry.mjs": ["a.mjs"] } };
  const dependent = { op: "batch", moves: [moves[1]], imports: finalImports };
  const effect = {
    op: "batch",
    moves: [{ source: "entry.mjs", target: "ready.mjs", units: [2], importOrder: ["b.mjs"] }],
    imports: { "entry.mjs": ["b.mjs", "ready.mjs"] },
  };
  const log = [dependent, seed, dependent, dependent, effect];
  const stopped = split("retry-atomic", log);
  assert.equal(stopped.status, 1);
  assert.equal(stopped.verdict.refusal.operation, 1);
  const kept = certified("retry-batch", log, entry, ["--keep-going"]);
  assert.deepEqual(kept.verdict.accepted, [2, 3, 5]);
  assert.deepEqual(
    kept.verdict.guarantees.map(({ operation }) => operation),
    [2, 3, 5]
  );
  const [early, stale] = kept.verdict.refused;
  assert.deepEqual([early.operation, stale.operation], [1, 4]);
  assert.deepEqual(early.request, dependent);
  assert.deepEqual(stale.request, dependent);
  assert.equal(early.reason, stopped.verdict.refusal.reason);
  assert.match(early.reason, /missing entry\.mjs/);
  assert.match(stale.reason, /target `b\.mjs` must be a new module/);
  const strict = certified("retry-replay", [seed, dependent, effect]);
  assert.deepEqual(tree(kept.out), tree(strict.out));
});

test("a declared import list adds a bare import, in a log of moves or in a batch", () => {
  const source = "ordered-entry.mjs";
  const input = path.join(tmp, source);
  writeFileSync(input, "const a = 1; const b = 2; export { a, b };");
  const moves = [
    { source, target: "first.mjs", units: [0], importOrder: [] },
    { source, target: "second.mjs", units: [1], importOrder: ["first.mjs"] },
  ];
  for (const [name, log] of [
    [
      "declared-log",
      [
        { ...moves[0], imports: { [source]: ["first.mjs"] } },
        { ...moves[1], imports: { [source]: ["first.mjs", "second.mjs"] } },
      ],
    ],
    ["declared-batch", [{ op: "batch", moves, imports: { [source]: ["first.mjs", "second.mjs"] } }]],
  ]) {
    const result = certified(name, log, input);
    assert.match(readFileSync(path.join(result.out, "second.mjs"), "utf8"), /import ["']\.\/first\.mjs["']/);
  }
});

test("a batch accepts moves whose intermediate layout is refused", () => {
  // Alone, `b` must import `a` from the entry, which would gain an export.
  const reversed = [
    { ...moves[1], importOrder: ["entry.mjs"], imports: finalImports },
    { ...moves[0], imports: finalImports },
  ];
  const sequential = split("reversed-sequential", reversed);
  assert.equal(sequential.status, 1);
  assert.equal(sequential.verdict.refusal.operation, 1);
  // In a batch, `b` declares its imports in the final layout: `a.mjs`, which the next move creates.
  certified("reversed-batch", [{ op: "batch", moves: [moves[1], moves[0]], imports: finalImports }]);
});

test("a refused batch implicates the move that runs an effect early, and publishes nothing", () => {
  const early = { source: "entry.mjs", target: "late.mjs", units: [3], importOrder: ["b.mjs"] };
  const { status, verdict } = split("refused", [
    { op: "batch", moves: [...moves, early], imports: { "entry.mjs": ["b.mjs", "late.mjs"] } },
  ]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.refusal.operation, 1);
  assert.deepEqual(verdict.refusal.implicated, [3]);
});

test("a refused effect order leaves the earlier batch available to a corrected batch", () => {
  const prefix = { op: "batch", moves, imports: finalImports };
  const effects = (order) => ({
    op: "batch",
    moves: [
      { source: "entry.mjs", target: "ready.mjs", units: [2], importOrder: ["b.mjs"] },
      { source: "entry.mjs", target: "late.mjs", units: [3], importOrder: ["b.mjs"] },
    ],
    imports: { "entry.mjs": ["b.mjs", ...order] },
  });
  const early = effects(["late.mjs", "ready.mjs"]);
  const ordered = effects(["ready.mjs", "late.mjs"]);
  const log = [prefix, early, ordered];
  const stopped = split("effects-atomic", log);
  assert.equal(stopped.status, 1);
  assert.equal(stopped.verdict.refusal.operation, 2);
  const kept = certified("keep-batches", log, entry, ["--keep-going"]);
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
  assert.equal(failure.reason, stopped.verdict.refusal.reason);
  assert.deepEqual(failure.request, early);
  assert.deepEqual(
    failure.scheduleFailure.movedUnits.map(({ id }) => id),
    [3]
  );
  assert.deepEqual(
    failure.scheduleFailure.crossedUnits.map(({ id }) => id),
    [2]
  );
  const strict = certified("ordered-batches", [prefix, ordered]);
  assert.deepEqual(tree(kept.out), tree(strict.out));
});

test("a batch move that cannot be planned is implicated by position", () => {
  const stale = { source: "entry.mjs", target: "again.mjs", units: [0], importOrder: [] };
  const { status, verdict } = split("stale", [{ op: "batch", moves: [...moves, stale], imports: finalImports }]);
  assert.equal(status, 1);
  assert.equal(verdict.refusal.operation, 1);
  assert.deepEqual(verdict.refusal.implicated, [3]);
});

test("a stale second selection refuses the whole group and leaves its first target free", () => {
  const source = "entry.mjs";
  const data = { target: "data.mjs", units: [0, 1], importOrder: [] };
  const stale = {
    op: "phases",
    source,
    imports: { [source]: ["data.mjs", "again.mjs"] },
    phases: [data, { target: "again.mjs", units: [1], importOrder: [] }],
  };
  const retry = { op: "phases", source, imports: { [source]: ["data.mjs"] }, phases: [data] };
  const { verdict, out } = certified("retry-group", [stale, retry], entry, ["--keep-going"]);
  assert.deepEqual(verdict.accepted, [2]);
  assert.deepEqual(verdict.checks, [{ operation: 2, ids: [2], request: retry }]);
  const [failure] = verdict.refused;
  assert.equal(failure.operation, 1);
  assert.deepEqual(failure.request, stale);
  assert.deepEqual(failure.implicated, [2]);
  assert.match(failure.reason, /^phase 2: source unit 1 belongs to .data\.mjs./);
  assert.deepEqual(tree(out), tree(certified("retry-alone", [retry]).out));
});

test("startup phases preserve order through declared value and effect-only imports", () => {
  const phases = [
    { target: "data.mjs", units: [0, 1], importOrder: [] },
    { target: "ready.mjs", units: [2], importOrder: ["data.mjs"] },
    { target: "late.mjs", units: [3], importOrder: ["ready.mjs", "data.mjs"] },
  ];
  const source = "entry.mjs";
  const request = { op: "phases", source, phases, imports: { [source]: ["late.mjs", "data.mjs", "ready.mjs"] } };
  const { out, verdict } = certified("phases", [request]);
  assert.deepEqual(verdict.checks, [{ operation: 1, ids: [1], request }]);
  const declared = certified("explicit-edges", [
    {
      op: "batch",
      moves: [
        { source, ...phases[0], importOrder: [] },
        { source, ...phases[1], importOrder: ["data.mjs"] },
        { source, ...phases[2], importOrder: ["ready.mjs", "data.mjs"] },
      ],
      // The entry also keeps the direct request for the side-effect module.
      imports: { [source]: ["late.mjs", "data.mjs", "ready.mjs"] },
    },
  ]);
  assert.deepEqual(tree(out), tree(declared.out));
  assert.match(readFileSync(path.join(out, "late.mjs"), "utf8"), /import ["']\.\/ready\.mjs["']/);

  const reversed = split("reversed-phases", [
    {
      op: "phases",
      source: "entry.mjs",
      phases: [
        phases[0],
        { ...phases[2], importOrder: ["data.mjs"] },
        { ...phases[1], importOrder: ["late.mjs", "data.mjs"] },
      ],
      imports: { [source]: ["ready.mjs", "data.mjs", "late.mjs"] },
    },
  ]);
  assert.equal(reversed.status, 1);
  assert.match(reversed.verdict.reason, /startup order.*entry\.mjs unit 2.*entry\.mjs unit 3/);
});

test("split a returning owner without running its middle dependency first", async () => {
  const source = "catalog.mjs";
  const input = path.join(tmp, source);
  const start = 'export const state = { trace: "A" };';
  const middle = 'export const item = { state, value: state.trace += "B" };';
  const finish = 'export const result = item.state.trace += "A";';
  writeFileSync(input, [start, middle, finish].join("\n"));
  const opening = { target: "catalog.start.mjs", units: [0], importOrder: [] };
  const body = { target: "item.mjs", units: [1], importOrder: ["catalog.start.mjs"] };
  const plan = (phases, order) => [{ op: "phases", source, phases, imports: { [source]: order } }];
  const { out } = certified("returning", plan([opening, body], ["catalog.start.mjs", "item.mjs"]), input);
  const api = await import(path.join(out, source));
  assert.equal(api.result, "ABA");
  assert.equal(api.item.value, "AB");
  assert.equal(api.item, (await import(path.join(out, body.target))).item);
  assert.equal(api.state, (await import(path.join(out, opening.target))).state);
  assert.equal(api.item.state, api.state);
  for (const [label, steps, order] of [
    ["early", [{ ...body, importOrder: [source] }], ["item.mjs"]],
    [
      "backwards",
      [
        { ...body, importOrder: ["catalog.start.mjs"] },
        { ...opening, importOrder: ["item.mjs"] },
      ],
      ["catalog.start.mjs", "item.mjs"],
    ],
  ]) {
    const { status, verdict } = split(label, plan(steps, order), input);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, /phases change startup order/);
  }
  const early = path.join(tmp, "early-read.mjs");
  writeFileSync(early, [middle, start, finish].join("\n"));
  await assert.rejects(import(early), { name: "ReferenceError" });
});

test("extracting a reader before its provider leaves the reader's phase missing an import", () => {
  const source = "pipeline.mjs";
  const input = path.join(tmp, source);
  writeFileSync(
    input,
    "const seed = 7; const offset = 1; const value = seed * 6; export const result = value + offset;"
  );
  const setup = { source, target: "data.mjs", units: [0, 1], importOrder: [], imports: { [source]: ["data.mjs"] } };
  const reader = (from) => ({
    op: "phases",
    source,
    phases: [{ target: "reader.mjs", units: [2], importOrder: [from] }],
    imports: { [source]: ["data.mjs", "reader.mjs"] },
  });
  const provider = {
    op: "phases",
    source: "data.mjs",
    phases: [{ target: "seed.mjs", units: [0], importOrder: [] }],
    imports: { [source]: ["seed.mjs", "data.mjs"], "data.mjs": ["seed.mjs"] },
  };

  // Both extractions work from the same layout. Moving seed first lets the
  // reader name its final provider while offset keeps data.mjs live.
  function accepted(name, ...steps) {
    const { out } = certified(name, [setup, ...steps], input);
    return out;
  }
  accepted("provider-only", provider);
  const alone = accepted("reader-only", reader("data.mjs"));
  assert.match(readFileSync(path.join(alone, "reader.mjs"), "utf8"), /from "\.\/data\.mjs"/);
  const both = accepted("provider-first", provider, reader("seed.mjs"));
  assert.match(readFileSync(path.join(both, "reader.mjs"), "utf8"), /from "\.\/seed\.mjs"/);

  // The later phase cannot silently extend the earlier reader's import list.
  const { status, verdict } = split(
    "reader-first",
    [
      setup,
      reader("data.mjs"),
      {
        ...provider,
        imports: { [source]: ["data.mjs", "reader.mjs"], "data.mjs": ["seed.mjs"], "reader.mjs": ["data.mjs"] },
      },
    ],
    input
  );
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.refusal.operation, 3);
  assert.equal(verdict.refusal.reason, "reader.mjs: imports: missing seed.mjs (read by units [2])");
});

test("a phase preserves the current order even for otherwise exchangeable literals", () => {
  const input = path.join(tmp, "literals.mjs");
  writeFileSync(input, "const a = 1; const b = 2; export const sum = a + b;");
  const move = {
    source: "literals.mjs",
    target: "second.mjs",
    units: [1],
    importOrder: [],
    imports: { "literals.mjs": ["second.mjs"] },
  };
  certified("ordinary-literals", [move], input);
  const fixed = split(
    "phase-literals",
    [
      {
        op: "phases",
        source: move.source,
        imports: move.imports,
        phases: [{ target: move.target, units: move.units, importOrder: [] }],
      },
    ],
    input
  );
  assert.equal(fixed.status, 1);
  assert.match(fixed.verdict.reason, /expected literals\.mjs unit 0, found literals\.mjs unit 1/);

  // A preceding operation already moved b. The phase keeps that accepted
  // order while extracting a and leaving the public sum in the entry.
  certified(
    "phase-after-move",
    [
      move,
      {
        op: "phases",
        source: move.source,
        imports: { "literals.mjs": ["second.mjs", "first.mjs"] },
        phases: [{ target: "first.mjs", units: [0], importOrder: [] }],
      },
    ],
    input
  );
});

test("batch and phase splits keep retained readers and writers on the exported cell", async () => {
  const source = "counter-entry.mjs";
  const input = path.join(tmp, source);
  writeFileSync(
    input,
    "export let count = 7; export function bump() { return ++count; } export function read() { return count; }"
  );
  const counter = { target: "counter.mjs", units: [0, 1] };
  const reader = { target: "reader.mjs", units: [2] };
  const batch = (importOrder) => ({
    op: "batch",
    moves: [
      { source, ...counter, importOrder: [] },
      { source, ...reader, importOrder },
    ],
    imports: { [source]: ["counter.mjs", "reader.mjs"] },
  });
  const missing = split("missing-counter", [batch([])], input);
  assert.equal(missing.status, 1, JSON.stringify(missing.verdict));
  assert.match(missing.verdict.reason, /missing counter\.mjs/);

  async function exercise(file) {
    const api = await import(file);
    const { bump, read } = api;
    return [read(), bump(), api.count, read(), api.bump(), api.count, read()];
  }
  const original = await exercise(input);
  assert.deepEqual(original, [7, 8, 8, 8, 9, 9, 9]);
  for (const [name, operation] of [
    ["live-batch", batch([counter.target])],
    [
      "live-phases",
      {
        op: "phases",
        source,
        phases: [
          { ...counter, importOrder: [] },
          { ...reader, importOrder: [counter.target] },
        ],
        imports: { [source]: ["counter.mjs", "reader.mjs"] },
      },
    ],
  ]) {
    const { out } = certified(name, [operation], input);
    assert.deepEqual(await exercise(path.join(out, source)), original);
  }
});

test("check existing module imports on the batch and reject them on child moves", () => {
  const input = path.join(tmp, "imports.mjs");
  writeFileSync(input, "const a = 6; export const result = a + 1;");
  const move = { source: "imports.mjs", target: "part.mjs", units: [0], importOrder: [] };
  const imports = { "imports.mjs": ["part.mjs", "missing.mjs"] };
  const valid = { op: "batch", moves: [move], imports: { "imports.mjs": ["part.mjs"] } };
  const { out } = certified("valid-imports", [valid], input);
  assert.equal(observe(path.join(out, "part.mjs")), '["a"] {"a":6}\n');
  for (const [name, fields] of [
    ["missing", imports],
    ["empty", {}],
  ]) {
    const child = { ...move, imports: fields };
    const { status, verdict } = split(
      "child-imports-" + name,
      [{ op: "batch", moves: [child], imports: valid.imports }],
      input
    );
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, /move 1: .*imports.*batch level/);
  }
  for (const [name, operation] of [
    ["standalone", { ...move, imports }],
    ["batch", { op: "batch", moves: [move], imports }],
  ]) {
    const { status, verdict } = split("bad-imports-" + name, [operation], input);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, /missing\.mjs/);
  }
});

test("static callers enter a continuation around a retained URL and live cell", async () => {
  const dir = path.join(tmp, "retained-source");
  mkdirSync(dir);
  const input = path.join(dir, "entry.mjs");
  writeFileSync(
    input,
    `
    import { log } from "./before.mjs";
    import { here, count, bump, read } from "./store.mjs";
    import "./after.mjs";
    import { other } from "./second.mjs";
    export { log, here, count, bump, read, other };
  `
  );
  writeFileSync(path.join(dir, "before.mjs"), 'export const log = { trace: "A" };');
  writeFileSync(
    path.join(dir, "store.mjs"),
    `
    import { log } from "./before.mjs";
    log.trace += "B";
    export const here = () => import.meta.url;
    export let count = 0;
    export function bump() { return ++count; }
    log.trace += "C";
    export const read = () => count;
  `
  );
  writeFileSync(path.join(dir, "after.mjs"), 'import { log } from "./before.mjs"; log.trace += "D";');
  writeFileSync(path.join(dir, "second.mjs"), 'import { count } from "./store.mjs"; export const other = () => count;');
  const phases = [
    { target: "prefix.mjs", units: [1], importOrder: ["before.mjs"] },
    { target: "effect.mjs", units: [5], importOrder: ["store.mjs", "before.mjs"] },
    { target: "reader.mjs", units: [6], importOrder: ["effect.mjs", "store.mjs"] },
  ];
  const plan = {
    op: "phases",
    source: "store.mjs",
    phases,
    imports: {
      "before.mjs": [],
      "store.mjs": ["prefix.mjs", "before.mjs", "reader.mjs"],
      "entry.mjs": ["before.mjs", "reader.mjs", "store.mjs", "after.mjs", "second.mjs"],
      "second.mjs": ["reader.mjs", "store.mjs"],
    },
  };
  const beforeContinuation = {
    op: "batch",
    moves: [{ source: "after.mjs", target: "finish.mjs", units: [1], importOrder: ["before.mjs"] }],
    imports: {
      "entry.mjs": ["before.mjs", "store.mjs", "after.mjs", "second.mjs"],
      "after.mjs": ["before.mjs", "finish.mjs"],
      "second.mjs": ["store.mjs"],
    },
  };
  // The phase explicitly replaces the second caller's earlier request row.
  const { out } = certified("retained-body", [beforeContinuation, plan], input, ["--lower-all"]);
  for (const root of [dir, out]) {
    const api = await import(path.join(root, "entry.mjs"));
    const file = path.join(root, "store.mjs");
    const store = await import(file);
    assert.deepEqual(Object.keys(store), ["bump", "count", "here", "read"]);
    assert.equal(api.here(), pathToFileURL(file).href);
    assert.equal(api.log.trace, "ABCD");
    assert.equal(api.read(), 0);
    assert.equal(api.bump(), 1);
    assert.deepEqual([api.count, api.read(), api.other(), store.count], [1, 1, 1, 1]);
  }
  const emitted = tree(out);
  assert.match(emitted["entry.mjs"], /before\.mjs.*reader\.mjs.*store\.mjs.*after\.mjs/s);
  assert.match(emitted["second.mjs"], /reader\.mjs.*store\.mjs/s);
  // The second static caller still reads count from store. Naming just the
  // continuation would drop that binding dependency.
  const droppedStore = { ...plan, imports: { ...plan.imports, "second.mjs": ["reader.mjs"] } };
  const locked = split("fixed-caller", [beforeContinuation, droppedStore], input, ["--lower-all"]);
  assert.equal(locked.status, 1, JSON.stringify(locked.verdict));
  assert.equal(locked.verdict.refusal.operation, 2);
  assert.match(locked.verdict.reason, /second\.mjs: imports: missing store\.mjs/);

  const reversed = split(
    "retained-reversed",
    [
      {
        ...plan,
        phases: [
          phases[0],
          { ...phases[2], importOrder: ["store.mjs"] },
          { ...phases[1], importOrder: ["reader.mjs", "before.mjs"] },
        ],
        imports: {
          ...plan.imports,
          "after.mjs": ["before.mjs"],
          "entry.mjs": ["before.mjs", "effect.mjs", "reader.mjs", "store.mjs", "after.mjs", "second.mjs"],
        },
      },
    ],
    input,
    ["--lower-all"]
  );
  assert.equal(reversed.status, 1, JSON.stringify(reversed.verdict));
  assert.match(reversed.verdict.reason, /startup order.*store\.mjs unit 5.*store\.mjs unit 6/);
});
