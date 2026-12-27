import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

// Each exchange is authored as a selector module. A back-edge to the entry
// is requested only when the moved code reads a binding left there.
function stageExchange(source, { bindings, importsEntry = false, expectedExit = 0 }) {
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [
      {
        name: "values",
        bindings,
        imports: importsEntry ? [{ chunk: "main" }] : [],
      },
    ],
    mode: "equivalence_only",
    expectedExit,
  });
  return {
    entry,
    out,
    verdict,
    certifiedEntry() {
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/values.mjs"]);
      return path.join(out, "entry.mjs");
    },
    refuse() {
      assert.equal(verdict.status, "rejected");
      return verdict;
    },
  };
}

function source(writes, reverse = false) {
  const left = writes ? "const left = mark(30);" : "const left = 30;";
  const right = writes ? "const right = mark(5);" : "const right = 5;";
  const middle = "let middle = true;";
  return `
    export var live;
    export async function start() {
      live = 0;
      const delta = await Promise.resolve(2);
      live = live + left + (middle ? 5 : 0) + right + delta;
      return live;
    }
    export const result = start();
    ${(reverse ? [right, left, middle] : [left, middle, right]).join("\n")}
    export const alias = right;
    export function mark(value) { live = value; return value; }`;
}

function aliasSource(kind, spareKind = "const", aliasKind = "const") {
  return `
    export async function start() {
      const delta = await Promise.resolve(2);
      return alias + delta;
    }
    export const result = start();
    export ${kind} seed = 32;
    export ${spareKind} spare = 5;
    export ${aliasKind} alias = seed;`;
}

async function observe(file, expected) {
  const api = await import(pathToFileURL(file));
  assert.equal(api.alias, 5);
  assert.equal(await api.result, expected);
  assert.equal(api.live, expected);
}

for (const writes of [false, true]) {
  test(writes ? "refuse writes observed on resume" : "exchange two literals after suspension", async () => {
    const run = stageExchange(source(writes), {
      bindings: ["result", "right"],
      importsEntry: true,
      expectedExit: writes ? 1 : 0,
    });
    await observe(run.entry, writes ? 47 : 42);
    if (writes) {
      assert.ok(run.refuse().refusal.scheduleFailure);
      const reordered = path.join(path.dirname(run.entry), "reordered.mjs");
      writeFileSync(reordered, source(true, true));
      await observe(reordered, 72);
    } else {
      await observe(run.certifiedEntry(), 42);
    }
  });
}

for (const dependent of [false, true]) {
  test(dependent ? "refuse moving var before its reader" : "exchange a var literal with a constant", async () => {
    const run = stageExchange(`const a = ${dependent ? "b" : "1"}; var b = 2; export { a, b };`, {
      bindings: ["b"],
      expectedExit: dependent ? 1 : 0,
    });
    const original = await import(pathToFileURL(run.entry));
    assert.equal(original.a, dependent ? undefined : 1);
    assert.equal(original.b, 2);
    if (dependent) {
      assert.ok(run.refuse().refusal.scheduleFailure);
    } else {
      const candidate = await import(pathToFileURL(run.certifiedEntry()));
      assert.equal(candidate.a, original.a);
      assert.equal(candidate.b, original.b);
    }
  });
}

for (const [spareKind, aliasKind] of [
  ["const", "const"],
  ["var", "const"],
  ["const", "var"],
]) {
  test(`exchange a ${aliasKind} alias with a ${spareKind} literal after suspension`, async () => {
    const run = stageExchange(aliasSource("var", spareKind, aliasKind), {
      bindings: ["start", "result", "seed", "alias"],
    });
    const original = await import(pathToFileURL(run.entry));
    assert.equal(original.alias, 32);
    assert.equal(await original.result, 34);
    const candidate = await import(pathToFileURL(run.certifiedEntry()));
    assert.equal(candidate.alias, 32);
    assert.equal(await candidate.result, 34);
  });
}

test("refuse moving the alias ahead of its lexical source", async () => {
  const run = stageExchange(aliasSource("const"), {
    bindings: ["start", "result", "alias"],
    importsEntry: true,
    expectedExit: 1,
  });
  const original = await import(pathToFileURL(run.entry));
  assert.equal(await original.result, 34);
  assert.ok(run.refuse().refusal.scheduleFailure);
});

test("move a constant call and a live alias past independent markers after suspension", async () => {
  const run = stageExchange(
    `
    export async function start() {
      const delta = await Promise.resolve(2);
      return answer + alias + delta;
    }
    export const result = start();
    function make() { return 8; }
    export var seed = 32;
    export const spare = "spare";
    export const alias = seed;
    export const marker = "ready";
    export const answer = make();`,
    { bindings: ["start", "result", "make", "seed", "alias", "answer"] }
  );
  for (const file of [run.entry, run.certifiedEntry()]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.result, 42);
    assert.deepEqual([api.answer, api.alias, api.spare, api.marker], [8, 32, "spare", "ready"]);
  }
});

test("refuse a callee that would read the crossed marker in its TDZ", async () => {
  const prefix = `
    export async function start() { return await Promise.resolve(2); }
    export const result = start();
    function make() { return marker; }`;
  const marker = 'export const marker = "ready";';
  const call = "export const answer = make();";
  const run = stageExchange(prefix + marker + call, {
    bindings: ["start", "result", "make", "answer"],
    importsEntry: true,
    expectedExit: 1,
  });
  assert.ok(run.refuse().refusal.scheduleFailure);
});

test("exchange two independent aliases while an async consumer is suspended", async () => {
  const run = stageExchange(
    `
    export async function start() {
      const delta = await Promise.resolve(2);
      return a + b + delta;
    }
    export const result = start();
    export var first = 32;
    export var second = 8;
    export const a = first;
    export const b = second;`,
    { bindings: ["start", "result", "first", "second", "b"], importsEntry: true }
  );
  for (const file of [run.entry, run.certifiedEntry()]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.result, 42);
    assert.deepEqual([api.a, api.b], [32, 8]);
  }
});

for (const writes of [false, true]) {
  test(writes ? "refuse a var reset after an async write" : "move a redundant var reset across await", async () => {
    const source = `
      export async function start() {
        ${writes ? "moved = 9;" : ""}
        const d = await Promise.resolve(2);
        return 40 + d;
      }
      export const result = start();
      export var moved = undefined;`;
    const run = stageExchange(source, {
      bindings: writes ? ["start", "moved"] : ["moved"],
      expectedExit: writes ? 1 : 0,
    });
    const api = await import(pathToFileURL(run.entry));
    assert.equal(await api.result, 42);
    assert.equal(api.moved, undefined);
    if (writes) {
      assert.ok(run.refuse().refusal.scheduleFailure);
    } else {
      const candidate = await import(pathToFileURL(run.certifiedEntry()));
      assert.equal(await candidate.result, 42);
      assert.equal(candidate.moved, undefined);
    }
  });
}

for (const rhs of ["[2, 3]", "[,,2]", "[a]"]) {
  test(`exchange arrays after suspension: ${rhs}`, async () => {
    const source = `
      export async function start() {
        const d = await Promise.resolve(2);
        return a[0] + d;
      }
      export const result = start();
      export const a = [40];
      export const b = ${rhs};`;
    const reads = rhs === "[a]";
    const run = stageExchange(source, {
      bindings: ["result", "b"],
      importsEntry: true,
      expectedExit: reads ? 1 : 0,
    });
    if (reads) {
      assert.ok(run.refuse().refusal.scheduleFailure);
      return;
    }
    for (const entry of [run.entry, run.certifiedEntry()]) {
      const api = await import(pathToFileURL(entry));
      assert.equal(await api.result, 42);
      assert.notEqual(api.a, api.b);
      assert.deepEqual(api.b, rhs === "[,,2]" ? Array(2).concat(2) : [2, 3]);
    }
  });
}

for (const [peer, element] of [
  ["1", "seed"],
  ["1", "a"],
  ["[1]", "seed"],
  ["[1]", "a"],
]) {
  test(`exchange [${element}] with ${peer} after suspension`, async () => {
    const source = `
      export async function start() {
        const d = await Promise.resolve(2);
        return b[0] + d;
      }
      export const result = start();
      export const seed = 40;
      export const a = ${peer};
      export const b = [${element}];`;
    const dependent = element === "a";
    const run = stageExchange(source, {
      bindings: ["result", "seed", "b"],
      importsEntry: true,
      expectedExit: dependent ? 1 : 0,
    });
    if (dependent) {
      assert.ok(run.refuse().refusal.scheduleFailure);
      return;
    }
    for (const entry of [run.entry, run.certifiedEntry()]) {
      const api = await import(pathToFileURL(entry));
      assert.equal(await api.result, 42);
      assert.deepEqual(api.b, [40]);
    }
  });
}
