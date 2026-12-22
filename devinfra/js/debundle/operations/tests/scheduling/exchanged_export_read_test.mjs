import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";

const fixture = path.join(import.meta.dirname, "../../fixtures", "exchanged_export_read");

function observeThrow(file) {
  const script = [
    "try {",
    "  await import(process.argv[1]);",
    "  process.stderr.write(JSON.stringify({ end: 'normal' }));",
    "} catch (error) {",
    "  process.stderr.write(JSON.stringify({ end: 'throw', name: error.name, seen: error.seen, live: error.live }));",
    "}",
  ].join("\n");
  const run = spawnSync(process.execPath, ["--input-type=module", "-e", script, pathToFileURL(file).href], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stderr);
}

function observeLive(file) {
  const script = [
    "try {",
    "  const entry = await import(process.argv[1]);",
    "  process.stdout.write(JSON.stringify({ end: 'normal', live: entry.live, moved: entry.moved, result: entry.result }));",
    "} catch (error) {",
    "  process.stdout.write(JSON.stringify({ end: 'throw', name: error.name }));",
    "}",
  ].join("\n");
  const run = spawnSync(process.execPath, ["--input-type=module", "-e", script, pathToFileURL(file).href], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stdout);
}

function check(entry, operations, out, status) {
  const run = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.status, status === 0 ? "accepted" : "rejected");
  assert.equal(existsSync(out), status === 0);
  return verdict;
}

test("strict startup refuses the throwing exchange while Node observes the original throw", () => {
  const entry = path.join(fixture, "entry.mjs");
  assert.deepEqual(observeThrow(entry), { end: "throw", name: "Stopped", seen: 7, live: 8 });

  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "exchanged-export-read-"));
  const out = path.join(root, "out");
  const verdict = check(entry, path.join(fixture, "operations.json"), out, 1);
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("the checker refuses a TDZ near-miss in strict mode without publishing output", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "exchanged-export-read-refusal-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    "export let live = 0; function readMoved() { live = moved; } readMoved(); export const moved = 7;\n"
  );
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "moved.mjs",
        units: [3],
        importOrder: [],
        imports: { "entry.mjs": ["moved.mjs"] },
      },
    ])
  );
  const verdict = check(entry, operations, out, 1);
  assert.equal(verdict.refusal.primaryCause, "direct");
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

const normalFixture = path.join(import.meta.dirname, "../../fixtures", "certified_exchanged_export_read");

function stageCertifiedExchange(source) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "certified-exchanged-export-read-"));
  const entry = path.join(root, "entry.mjs");
  copyFileSync(path.join(source, "entry.mjs"), entry);
  copyFileSync(path.join(fixture, "prefix.mjs"), path.join(root, "prefix.mjs"));
  return { root, entry, out: path.join(root, "out") };
}

test("certify a normal exchanged startup after an effectful prefix and preserve its live export", () => {
  const { entry, out } = stageCertifiedExchange(normalFixture);
  const original = observeLive(entry);
  assert.deepEqual(original, { end: "normal", live: 8, moved: 7, result: 8 });

  const verdict = check(entry, path.join(normalFixture, "operations.json"), out, 0);
  assert.ok(verdict.modules.includes("moved.mjs"), JSON.stringify(verdict.modules));
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.certificateStartup, {
    end: "normal",
    world: "reference",
    candidateCertifiedNormal: true,
  });
  assert.deepEqual(observeLive(path.join(out, "entry.mjs")), original);
});

test("strict startup refuses a move that crosses a live write and changes initializer order", () => {
  const negative = path.join(normalFixture, "changed_order");
  const { root, entry, out } = stageCertifiedExchange(negative);
  assert.deepEqual(observeLive(entry), { end: "normal", live: 1, moved: 1, result: 1 });

  const changed = path.join(root, "changed");
  mkdirSync(changed);
  writeFileSync(
    path.join(changed, "entry.mjs"),
    [
      'import { phase } from "../prefix.mjs";',
      'import { moved } from "./moved.mjs";',
      "export let live = 0;",
      "function writeLive() { live = phase; }",
      "writeLive();",
      "export { moved };",
      "export const result = moved;",
    ].join("\n")
  );
  writeFileSync(path.join(changed, "moved.mjs"), 'import { live } from "./entry.mjs"; export const moved = live;\n');
  assert.deepEqual(observeLive(path.join(changed, "entry.mjs")), { end: "throw", name: "ReferenceError" });

  const verdict = check(entry, path.join(negative, "operations.json"), out, 1);
  assert.equal(verdict.refusal.primaryCause, "direct");
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

const graphReadbackTraceSource =
  "const left = 40; const right = 2; let progress = 0; progress = progress + 1; " +
  "function tag(strings) { return 7; } " +
  "Promise.resolve().then(() => { progress = progress + 1; }); export { progress }; " +
  "export const functionName = tag.name; export const answer = left + right; " +
  "export const decoy = left + right; export const tagged = tag`x`;";

const rightChild = {
  source: "entry.mjs",
  target: "right.mjs",
  units: [1],
  importOrder: [],
};
const staleChild = { ...rightChild, target: "stale.mjs" };
const graphReadbackTraceMove = { ...rightChild, imports: { "entry.mjs": ["right.mjs"] } };
const graphReadbackTraceStaleMove = { ...staleChild, imports: { "entry.mjs": ["right.mjs", "stale.mjs"] } };
const graphReadbackTraceOperations = [
  { op: "batch", moves: [rightChild, staleChild], imports: { "entry.mjs": ["right.mjs", "stale.mjs"] } },
  graphReadbackTraceMove,
  graphReadbackTraceStaleMove,
  { op: "rename", module: "entry.mjs", binding: "tag", to: "renamedTag" },
];

test("the strict CLI publishes only the normal staged graph from the readback trace case", async () => {
  for (const ending of ["normal", "throw"]) {
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "graph-readback-trace-cli-"));
    const entry = path.join(root, "entry.mjs");
    const operations = path.join(root, "operations.json");
    const out = path.join(root, "out");
    writeFileSync(entry, graphReadbackTraceSource + (ending === "throw" ? " throw answer;" : ""));
    writeFileSync(operations, JSON.stringify(graphReadbackTraceOperations));

    const run = spawnSync(
      process.env.OPERATIONS,
      ["--keep-going", "--host-promise", "ecmascript", entry, operations, out],
      { encoding: "utf8" }
    );
    assert.ifError(run.error);
    const verdict = JSON.parse(run.stdout);

    if (ending === "throw") {
      assert.equal(run.status, 1, run.stdout + run.stderr);
      assert.equal(verdict.status, "rejected");
      assert.equal(verdict.reference.end, "threw");
      assert.equal(verdict.certificateStartup, undefined);
      assert.equal(existsSync(out), false);
      continue;
    }

    assert.equal(run.status, 2, run.stdout + run.stderr);
    assert.equal(verdict.status, "partial");
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.deepEqual(verdict.accepted, [2, 4]);
    assert.deepEqual(verdict.certificateStartup, {
      end: "normal",
      world: "reference",
      candidateCertifiedNormal: true,
    });
    assert.ok(verdict.modules.includes("right.mjs"), JSON.stringify(verdict.modules));
    assert.equal(existsSync(path.join(out, "entry.mjs")), true);
    assert.equal(existsSync(path.join(out, "right.mjs")), true);

    const emitted = await import(pathToFileURL(path.join(out, "entry.mjs")).href);
    assert.deepEqual(
      {
        answer: emitted.answer,
        decoy: emitted.decoy,
        functionName: emitted.functionName,
        progress: emitted.progress,
        tagged: emitted.tagged,
      },
      { answer: 42, decoy: 42, functionName: "renamedTag", progress: 2, tagged: 7 }
    );
  }
});

async function checkQueuedReaction(waitingSource, checkWaiting, afterObserved = "") {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reaction-rejection-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    `
    const left = 40;
    const right = 2;
    let progress = 0;
    progress = progress + 1;
    function tag(strings) { return 7; }
    export let written = 0;
    export let added;
    export function append(digit) {
      progress = progress * 10 + digit;
      return progress;
    }
    export const derived = Promise.resolve(right).then(n => {
      progress = progress + n;
      written = left + progress;
      added = Promise.resolve(5).then(append);
      throw written;
    });
    ${waitingSource}
    export const observed = derived.then(undefined, reason => {
      progress = progress * 10 + 6;
      return reason;
    });
    ${afterObserved}
    export { progress };
    export const functionName = tag.name;
    export const answer = left + right;
    export const decoy = left + right;
    export const tagged = tag\`x\`;
  `
  );
  writeFileSync(
    operations,
    JSON.stringify([graphReadbackTraceMove, { op: "rename", module: "entry.mjs", binding: "tag", to: "renamedTag" }])
  );
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "right.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(new Set([api.derived, api.waiting, api.added, api.observed]).size, 4);
    await assert.rejects(api.derived, (reason) => reason === 43);
    await checkWaiting(api);
    assert.equal(await api.added, 345);
    assert.equal(api.written, 43);
    assert.equal(await api.observed, 43);
  }
}

test("a job queued before a throw runs after the waiting job and before the rejection listener", async () => {
  await checkQueuedReaction(
    "export const waiting = Promise.resolve().then(() => { progress = progress * 10 + 4; });",
    async (api) => {
      assert.equal(await api.waiting, undefined);
      assert.equal(api.progress, 3456);
    }
  );
});

for (const completion of ["return", "throw"]) {
  test(`the bound callback delivers before an independent trailing job: ${completion}`, async () => {
    await checkQueuedReaction(
      `
      export function callback(digit) {
        progress = progress * 10 + digit;
        ${completion} progress;
      }
      export const deliver = callback.bind(undefined, 4);
      export const waiting = Promise.resolve().then(() => deliver() + 1);
      export const delivery = waiting.then(
        value => { progress = progress * 10 + 7; return value; },
        reason => { progress = progress * 10 + 8; return reason; }
      );
      export const other = Promise.resolve(${completion === "return" ? 35 : 34});`,
      async (api) => {
        const promises = [api.derived, api.waiting, api.added, api.observed, api.delivery, api.other, api.trailing];
        assert.equal(new Set(promises).size, promises.length);
        assert.equal(await api.other, await api.delivery);
        if (completion === "return") {
          assert.equal(await api.waiting, 35);
          assert.equal(await api.delivery, 35);
          assert.equal(await api.trailing, 34567);
          assert.equal(api.progress, 345679);
        } else {
          await assert.rejects(api.waiting, (reason) => reason === 34);
          assert.equal(await api.delivery, 34);
          assert.equal(await api.trailing, 34568);
          assert.equal(api.progress, 345689);
        }
      },
      `export const trailing = observed.then(() => {
        const before = progress;
        progress = progress * 10 + 9;
        return before;
      });`
    );
  });
}

const aliasMove = { ...graphReadbackTraceMove, units: [0, 1, 2, 3, 4, 6] };
const callMove = { ...graphReadbackTraceMove, units: [0, 1, 3] };
for (const [layout, prefix, operand, move] of [
  [
    "ordered",
    "function tag(strings) { return 7; } const unused = 0;",
    "tag`x`",
    { source: "entry.mjs", target: "tag.mjs", units: [0, 1], importOrder: [], imports: { "entry.mjs": ["tag.mjs"] } },
  ],
  ["alias", "", "7", aliasMove],
  ["live-alias", "", "7", aliasMove],
  ["exchange", "const left = 5; const right = 2;", "left + right", graphReadbackTraceMove],
  [
    "call",
    'function make() { return 7; } const alias = make; const left = make(); const marker = "ready"; export { alias, make, marker };',
    "left",
    callMove,
  ],
]) {
  for (const reject of [false, true]) {
    test(`${layout} split resumes an expression await: ${reject ? "caught rejection" : "fulfillment"}`, async () => {
      const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-resume-"));
      const entry = path.join(root, "entry.mjs");
      const operations = path.join(root, "operations.json");
      const out = path.join(root, "out");
      const expected = reject ? 38 : 49;
      const alias = layout === "alias" || layout === "live-alias";
      const seedKind = layout === "live-alias" ? "var" : "const";
      writeFileSync(
        entry,
        `
      ${prefix}
      export var live;
      async function start() {
        live = 1;
        try {
          live = ${operand} + (await Promise.${reject ? "reject" : "resolve"}(2)) + late;
        } catch (reason) {
          live = late - reason;
        }
        return live + 1;
      }
      async function other() { return ${expected + 1}; }
      export const result = start();
      ${alias ? `export ${seedKind} seed = 40; export const spare = 5; export const late = seed;` : "export const late = 40;"}
      export const twin = ${expected};
      export const decoy = other();`
      );
      const owner = alias ? move.target : "entry.mjs";
      writeFileSync(
        operations,
        JSON.stringify([move, { op: "rename", module: owner, binding: "start", to: "renamedStart" }])
      );
      const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
        encoding: "utf8",
      });
      assert.ifError(run.error);
      assert.equal(run.status, 0, run.stdout + run.stderr);
      const verdict = JSON.parse(run.stdout);
      assert.equal(verdict.mode, "certified-startup");
      assert.equal(verdict.status, "accepted");
      assert.equal(verdict.reference.end, "normal");
      assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

      // The proof fixture additionally inspects the saved activation before draining.
      const emitted = spawnSync(
        process.env.MACHINE_EMITTER,
        [entry, path.join(root, "staged"), reject ? "reject" : "fulfill", layout],
        {
          encoding: "utf8",
        }
      );
      assert.ifError(emitted.error);
      assert.equal(emitted.status, 0, emitted.stdout + emitted.stderr);
      for (const file of [entry, path.join(out, "entry.mjs")]) {
        const api = await import(pathToFileURL(file));
        if (alias) {
          assert.equal(api.late, 40);
          assert.equal(api.spare, 5);
        }
        if (layout === "call") {
          assert.equal(api.alias, api.make);
          assert.equal(api.alias(), 7);
          assert.equal(api.marker, "ready");
        }
        assert.notEqual(api.result, api.decoy);
        const returned = api.result;
        assert.equal(await returned, expected + 1);
        assert.equal(api.result, returned);
        assert.equal(await api.decoy, expected + 1);
        assert.equal(api.live, expected);
        assert.equal(api.twin, api.live);
      }
    });
  }
}

test("a conditional callee replacement can expose the marker before the await", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-replace-"));
  const entry = path.join(root, "entry.mjs");
  const control = path.join(root, "reordered.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  const source = (first, second) => `
    function make() { return 7; }
    if (make) make = () => marker;
    ${first}
    ${second}
    async function start() { return left + (await Promise.resolve(2)); }
    export const result = start();`;
  const call = "const left = make();";
  const marker = 'const marker = "ready";';
  writeFileSync(entry, source(call, marker));
  writeFileSync(control, source(marker, call));
  await assert.rejects(import(pathToFileURL(entry)), ReferenceError);
  assert.equal(await (await import(pathToFileURL(control))).result, "ready2");

  writeFileSync(operations, JSON.stringify([callMove]));
  const verdict = check(entry, operations, out, 1);
  assert.equal(verdict.certificateStartup, undefined);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 2 and 3\b/);
  const emitted = spawnSync(process.env.MACHINE_EMITTER, [entry, out, "fulfill", "call"], { encoding: "utf8" });
  assert.ifError(emitted.error);
  assert.equal(emitted.status, 1, emitted.stdout + emitted.stderr);
  assert.match(emitted.stderr, /missing all-outcomes move/);
  assert.equal(existsSync(out), false);
});

test("the suspended exchange refuses to hide a temporal dead zone", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-tdz-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    "const left = right; const right = 2; async function start() { return 1 + (await left); } export const result = start();"
  );
  await assert.rejects(import(pathToFileURL(entry)), ReferenceError);
  writeFileSync(operations, JSON.stringify([graphReadbackTraceMove]));
  const verdict = check(entry, operations, out, 1);
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
  const emitted = spawnSync(process.env.MACHINE_EMITTER, [entry, out, "fulfill", "exchange"], { encoding: "utf8" });
  assert.ifError(emitted.error);
  assert.equal(emitted.status, 1, emitted.stdout + emitted.stderr);
  assert.match(emitted.stderr, /missing all-outcomes move/);
  assert.equal(existsSync(out), false);
});

test("an exchanged startup drains two successive expression awaits", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-twice-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    `
    const left = 3;
    const right = 4;
    export var progress;
    async function start() {
      progress = left + (await Promise.resolve(right));
      progress = progress * (await Promise.resolve(2));
      return progress + 1;
    }
    export const finished = start();`
  );
  writeFileSync(
    operations,
    JSON.stringify([
      graphReadbackTraceMove,
      { op: "rename", module: "entry.mjs", binding: "start", to: "renamedStart" },
    ])
  );
  const stock = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(stock.error);
  assert.equal(stock.status, 0, stock.stdout + stock.stderr);
  const verdict = JSON.parse(stock.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  const emitted = spawnSync(process.env.MACHINE_EMITTER, [entry, path.join(root, "staged"), "twice", "exchange"], {
    encoding: "utf8",
  });
  assert.ifError(emitted.error);
  assert.equal(emitted.status, 0, emitted.stdout + emitted.stderr);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.finished, 15);
    assert.equal(api.progress, 14);
  }
});

test("a stop in a resumed activation prevents certified publication", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-drain-stop-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    `
    const left = 3;
    const right = 4;
    async function start() {
      const value = left + (await Promise.resolve(right));
      const other = Promise.resolve({});
      other.constructor = {};
      return value + (await other);
    }
    export const result = start();`
  );
  writeFileSync(operations, JSON.stringify([graphReadbackTraceMove]));
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.phase, "jobs");
  assert.equal(verdict.reference.cause, "model");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});
