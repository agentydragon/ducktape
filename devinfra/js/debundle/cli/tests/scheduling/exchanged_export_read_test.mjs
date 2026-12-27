import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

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

test("strict startup refuses the throwing exchange while Node observes the original throw", () => {
  const entry = path.join(fixture, "entry.mjs");
  assert.deepEqual(observeThrow(entry), { end: "throw", name: "Stopped", seen: 7, live: 8 });

  const verdict = runSelectorSpec({
    source: readFileSync(entry, "utf8"),
    files: { "prefix.mjs": readFileSync(path.join(fixture, "prefix.mjs"), "utf8") },
    chunks: [{ name: "prefix", file: "prefix.mjs" }],
    owners: [{ name: "moved", bindings: ["moved"] }],
    entryImports: [{ chunk: "prefix" }, "moved"],
    expectedExit: 1,
  }).verdict;
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.certificateStartup, undefined);
});

test("the checker refuses a TDZ near-miss in strict mode without publishing output", () => {
  const verdict = runSelectorSpec({
    source: "export let live = 0; function readMoved() { live = moved; } readMoved(); export const moved = 7;\n",
    owners: [{ name: "moved", bindings: ["moved"] }],
    expectedExit: 1,
  }).verdict;
  assert.equal(verdict.refusal.primaryCause, "direct");
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
});

const normalFixture = path.join(import.meta.dirname, "../../fixtures", "certified_exchanged_export_read");

test("certify a normal exchanged startup after an effectful prefix and preserve its live export", () => {
  const source = readFileSync(path.join(normalFixture, "entry.mjs"), "utf8");
  const { entry, out, verdict } = runSelectorSpec({
    source,
    files: { "prefix.mjs": readFileSync(path.join(fixture, "prefix.mjs"), "utf8") },
    chunks: [{ name: "prefix", file: "prefix.mjs" }],
    owners: [{ name: "moved", bindings: ["moved"] }],
    entryImports: [{ chunk: "prefix" }, "moved"],
  });
  const original = observeLive(entry);
  assert.deepEqual(original, { end: "normal", live: 8, moved: 7, result: 8 });

  assert.ok(verdict.modules.includes("main/moved.mjs"), JSON.stringify(verdict.modules));
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(verdict.certificateStartup, {
    end: "normal",
    world: "deployment",
    candidateCertifiedNormal: true,
  });
  assert.deepEqual(observeLive(path.join(out, "entry.mjs")), original);
});

test("strict startup refuses a move that crosses a live write and changes initializer order", () => {
  const negative = path.join(normalFixture, "changed_order");
  const source = readFileSync(path.join(negative, "entry.mjs"), "utf8").replace("../prefix.mjs", "./prefix.mjs");
  const { entry, verdict } = runSelectorSpec({
    source,
    files: { "prefix.mjs": readFileSync(path.join(fixture, "prefix.mjs"), "utf8") },
    chunks: [{ name: "prefix", file: "prefix.mjs" }],
    owners: [{ name: "moved", bindings: ["moved"], imports: [{ chunk: "main" }] }],
    entryImports: [{ chunk: "prefix" }, "moved"],
    expectedExit: 1,
  });
  assert.deepEqual(observeLive(entry), { end: "normal", live: 1, moved: 1, result: 1 });
  assert.equal(verdict.refusal.primaryCause, "direct");
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
});

async function checkQueuedReaction(waitingSource, checkWaiting, afterObserved = "") {
  const source = `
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
  `;
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [{ name: "right", bindings: ["right"] }],
    host: { builtins: ["ecmascript"] },
  });
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/right.mjs"]);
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

for (const [layout, prefix, operand] of [
  ["ordered", "function tag(strings) { return 7; } const unused = 0;", "tag`x`"],
  ["alias", "", "7"],
  ["live-alias", "", "7"],
  ["exchange", "const left = 5; const right = 2;", "left + right"],
  [
    "call",
    'function make() { return 7; } const alias = make; const left = make(); const marker = "ready"; export { alias, make, marker };',
    "left",
  ],
]) {
  for (const reject of [false, true]) {
    test(`${layout} split resumes an expression await: ${reject ? "caught rejection" : "fulfillment"}`, async () => {
      const expected = reject ? 38 : 49;
      const alias = layout === "alias" || layout === "live-alias";
      const seedKind = layout === "live-alias" ? "var" : "const";
      const source = `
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
      export const decoy = other();`;
      const start = { local: "start", name: "renamedStart" };
      const bindings = {
        ordered: ["tag", "unused", "live", start, "result", "late"],
        alias: ["live", start, "result", "seed", "spare", "late"],
        "live-alias": ["live", start, "result", "seed", "spare", "late"],
        exchange: ["live", start, "result", "left", "right", "late"],
        call: ["live", start, "result", "make", "alias", "left", "marker", "late"],
      }[layout];
      const { entry, out, verdict } = runSelectorSpec({
        source,
        owners: [{ name: "resume", bindings }],
        host: { builtins: ["ecmascript"] },
      });
      assert.equal(verdict.mode, "certified_startup");
      assert.equal(verdict.reference.end, "normal");
      assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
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

  const verdict = runSelectorSpec({
    source: source(call, marker),
    owners: [{ name: "left", bindings: ["left"], imports: [{ chunk: "main" }] }],
    host: { builtins: ["ecmascript"] },
    expectedExit: 1,
  }).verdict;
  assert.equal(verdict.certificateStartup, undefined);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("the suspended exchange refuses to hide a temporal dead zone", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-tdz-"));
  const entry = path.join(root, "entry.mjs");
  const source =
    "const left = right; const right = 2; async function start() { return 1 + (await left); } export const result = start();";
  writeFileSync(entry, source);
  await assert.rejects(import(pathToFileURL(entry)), ReferenceError);
  const verdict = runSelectorSpec({
    source,
    owners: [{ name: "left", bindings: ["left"], imports: [{ chunk: "main" }] }],
    host: { builtins: ["ecmascript"] },
    expectedExit: 1,
  }).verdict;
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
});

test("an exchanged startup drains two successive expression awaits", async () => {
  const source = `
    const left = 3;
    const right = 4;
    export var progress;
    async function start() {
      progress = left + (await Promise.resolve(right));
      progress = progress * (await Promise.resolve(2));
      return progress + 1;
    }
    export const finished = start();`;
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [
      {
        name: "async",
        bindings: ["left", "right", "progress", { local: "start", name: "renamedStart" }, "finished"],
      },
    ],
    host: { builtins: ["ecmascript"] },
  });
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.finished, 15);
    assert.equal(api.progress, 14);
  }
});

test("a stop in a resumed activation prevents certified publication", () => {
  const source = `
    const left = 3;
    const right = 4;
    async function start() {
      const value = left + (await Promise.resolve(right));
      const other = Promise.resolve({});
      other.constructor = {};
      return value + (await other);
    }
    export const result = start();`;
  const verdict = runSelectorSpec({
    source,
    owners: [{ name: "math", bindings: ["left", "right"] }],
    host: { builtins: ["ecmascript"] },
    expectedExit: 1,
  }).verdict;
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.phase, "jobs");
  assert.equal(verdict.reference.cause, "model");
  assert.equal(verdict.certificateStartup, undefined);
});
