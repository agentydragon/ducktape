import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { strictRefusal } from "./check_move.mjs";
import { certify } from "./exchange_checks.mjs";

// Even [] declares the target's imports for later moves. The generic stageMove omits this field.
function stageExchange(text, { units, importOrder, flags = ["--host-promise", "ecmascript"] }) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, text);
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units, importOrder }]));
  return {
    root,
    entry,
    certifiedEntry() {
      const verdict = certify(entry, operations, out, flags);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
      return path.join(out, "entry.mjs");
    },
    refuse: () => strictRefusal([...flags, entry, operations, out]),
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

function mixedAliasSource(reordered = false) {
  const afterSeed = reordered
    ? ["export const extra = 7;", "export const alias = seed;", "export const spare = 5;"]
    : ["export const spare = 5;", "export const alias = seed;", "export const extra = 7;"];
  return `
    export async function start() {
      const delta = await Promise.resolve(2);
      return alias + delta;
    }
    export const result = start();
    export const seed = 32;
    ${afterSeed.join("\n")}`;
}

async function observe(file, expected) {
  const api = await import(pathToFileURL(file));
  assert.equal(api.alias, 5);
  assert.equal(await api.result, expected);
  assert.equal(api.live, expected);
}

for (const writes of [false, true]) {
  test(writes ? "refuse writes observed on resume" : "exchange two literals after suspension", async () => {
    const { root, entry, certifiedEntry, refuse } = stageExchange(source(writes), {
      units: [2, 5],
      importOrder: ["entry.mjs"],
    });
    await observe(entry, writes ? 47 : 42);
    execFileSync(process.env.MACHINE_EXCHANGE, [entry, writes ? "writes" : "literals"]);
    if (writes) {
      assert.ok(refuse().refusal.scheduleFailure);
      const control = path.join(root, "reordered.mjs");
      writeFileSync(control, source(true, true));
      await observe(control, 72);
    } else {
      await observe(certifiedEntry(), 42);
    }
  });
}

for (const dependent of [false, true]) {
  test(dependent ? "refuse moving var before its reader" : "exchange a var literal with a constant", async () => {
    const { entry, certifiedEntry, refuse } = stageExchange(
      `const a = ${dependent ? "b" : "1"}; var b = 2; export { a, b };`,
      { units: [1], importOrder: [], flags: [] }
    );
    const original = await import(pathToFileURL(entry));
    assert.equal(original.a, dependent ? undefined : 1);
    assert.equal(original.b, 2);
    if (dependent) {
      assert.ok(refuse().refusal.scheduleFailure);
    } else {
      const candidate = await import(pathToFileURL(certifiedEntry()));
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
    const { entry, certifiedEntry } = stageExchange(aliasSource("var", spareKind, aliasKind), {
      units: [0, 1, 2, 4],
      importOrder: [],
    });
    const original = await import(pathToFileURL(entry));
    assert.equal(original.alias, 32);
    assert.equal(await original.result, 34);
    execFileSync(process.env.MACHINE_EXCHANGE, [entry, "alias"]);
    const candidate = await import(pathToFileURL(certifiedEntry()));
    assert.equal(candidate.alias, 32);
    assert.equal(await candidate.result, 34);
  });
}

test("compose an initialized alias exchange with an independent literal exchange", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-mixed-"));
  const entry = path.join(root, "entry.mjs");
  const reordered = path.join(root, "reordered.mjs");
  writeFileSync(entry, mixedAliasSource());
  writeFileSync(reordered, mixedAliasSource(true));
  const original = await import(pathToFileURL(entry));
  const candidate = await import(pathToFileURL(reordered));
  assert.equal(original.alias, 32);
  assert.equal(candidate.alias, 32);
  assert.equal(await original.result, 34);
  assert.equal(await candidate.result, 34);
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "mixed"]);
});

test("refuse moving the alias ahead of its lexical source", async () => {
  const { entry, refuse } = stageExchange(aliasSource("const"), { units: [0, 1, 4], importOrder: ["entry.mjs"] });
  const original = await import(pathToFileURL(entry));
  assert.equal(await original.result, 34);
  // With seed first, the reached-state proof still works for a lexical source.
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "lexical"]);
  // Leave seed behind: the alias now reads an uninitialized binding.
  refuse();
});

test("move a constant call and a live alias past independent markers after suspension", async () => {
  const { entry, certifiedEntry } = stageExchange(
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
    { units: [0, 1, 2, 3, 5, 7], importOrder: [] }
  );
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "constant"]);
  for (const file of [entry, certifiedEntry()]) {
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
  const { root, entry, refuse } = stageExchange(prefix + marker + call, {
    units: [0, 1, 2, 4],
    importOrder: ["entry.mjs"],
  });
  const control = path.join(root, "control.mjs");
  writeFileSync(control, prefix + call + marker);
  assert.equal((await import(pathToFileURL(entry))).answer, "ready");
  await assert.rejects(import(pathToFileURL(control)), ReferenceError);
  assert.ok(refuse().refusal.scheduleFailure);
});

test("exchange two independent aliases while an async consumer is suspended", async () => {
  const { entry, certifiedEntry } = stageExchange(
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
    { units: [0, 1, 2, 3, 5], importOrder: ["entry.mjs"] }
  );
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "pair"]);
  for (const file of [entry, certifiedEntry()]) {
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
    const run = stageExchange(source, { units: writes ? [0, 2] : [2], importOrder: [] });
    const api = await import(pathToFileURL(run.entry));
    assert.equal(await api.result, 42);
    assert.equal(api.moved, undefined);
    execFileSync(process.env.MACHINE_EXCHANGE, [run.entry, writes ? "overwrite" : "noop"]);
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
    const run = stageExchange(source, { units: [1, 3], importOrder: ["entry.mjs"] });
    const reads = rhs === "[a]";
    execFileSync(process.env.MACHINE_EXCHANGE, [run.entry, reads ? "array-read" : "arrays"]);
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
    const run = stageExchange(source, { units: [1, 2, 4], importOrder: ["entry.mjs"] });
    const dependent = element === "a";
    execFileSync(process.env.MACHINE_EXCHANGE, [run.entry, dependent ? "array-dependency" : "array-element"]);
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

test("exchange negative and arithmetic initializers, preserving operand dependencies and throws", () => {
  const { entry } = stageExchange("const a = -3; var b = (2 + 3) * 4; function fail() { throw 7; }", {
    units: [1],
    importOrder: [],
  });
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "scalar"]);
});

test("a computed key can cross an independent write but must preserve reads, writes and throws", () => {
  const { entry } = stageExchange("const seed = 6; var peer = 2; const table = { [seed * 7]: 1 };", {
    units: [0, 2],
    importOrder: [],
  });
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "computed-key"]);
});

test("exchange nested allocations across a capture but reject an eager peer read", () => {
  for (const [mode, value] of [
    ["capture", "() => item"],
    ["immediate", "item"],
  ]) {
    const { entry } = stageExchange(
      `export var item = /word/g; export var box = {nested: [-1, !0, {value: ${value}}]};`,
      {
        units: [1],
        importOrder: [],
      }
    );
    execFileSync(process.env.MACHINE_EXCHANGE, [entry, mode]);
  }
});
