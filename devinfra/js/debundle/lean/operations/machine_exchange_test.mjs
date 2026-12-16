import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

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

function aliasSource(kind, spareKind = "const") {
  return `
    export async function start() {
      const delta = await Promise.resolve(2);
      return alias + delta;
    }
    export const result = start();
    export ${kind} seed = 32;
    export ${spareKind} spare = 5;
    export const alias = seed;`;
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
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-"));
    const entry = path.join(root, "entry.mjs");
    const operations = path.join(root, "operations.json");
    const out = path.join(root, "out");
    writeFileSync(entry, source(writes));
    writeFileSync(
      operations,
      JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [2, 5], importOrder: ["entry.mjs"] }])
    );
    await observe(entry, writes ? 47 : 42);
    execFileSync(process.env.MACHINE_EXCHANGE, [entry, writes ? "writes" : "literals"]);
    const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
      encoding: "utf8",
    });
    assert.equal(run.status, writes ? 1 : 0, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    if (writes) {
      const control = path.join(root, "reordered.mjs");
      writeFileSync(control, source(true, true));
      await observe(control, 72);
      assert.equal(verdict.status, "rejected");
      assert.ok(verdict.refusal.scheduleFailure);
      assert.equal(existsSync(out), false);
    } else {
      assert.equal(verdict.mode, "certified-startup");
      assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
      await observe(path.join(out, "entry.mjs"), 42);
    }
  });
}

for (const dependent of [false, true]) {
  test(dependent ? "refuse moving var before its reader" : "exchange a var literal with a constant", async () => {
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-var-"));
    const entry = path.join(root, "entry.mjs");
    const operations = path.join(root, "operations.json");
    const out = path.join(root, "out");
    writeFileSync(entry, `const a = ${dependent ? "b" : "1"}; var b = 2; export { a, b };`);
    writeFileSync(
      operations,
      JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [1], importOrder: [] }])
    );
    const original = await import(pathToFileURL(entry));
    assert.equal(original.a, dependent ? undefined : 1);
    assert.equal(original.b, 2);
    const run = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
    assert.equal(run.status, dependent ? 1 : 0, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    if (dependent) {
      assert.equal(verdict.status, "rejected");
      assert.ok(verdict.refusal.scheduleFailure);
      assert.equal(existsSync(out), false);
    } else {
      assert.equal(verdict.mode, "certified-startup");
      assert.equal(verdict.guarantee, "all-outcomes");
      const candidate = await import(pathToFileURL(path.join(out, "entry.mjs")));
      assert.equal(candidate.a, original.a);
      assert.equal(candidate.b, original.b);
    }
  });
}

for (const spareKind of ["const", "var"]) {
  test(`exchange an initialized alias with a ${spareKind} literal after suspension`, async () => {
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-alias-"));
    const entry = path.join(root, "entry.mjs");
    const operations = path.join(root, "operations.json");
    const out = path.join(root, "out");
    writeFileSync(entry, aliasSource("var", spareKind));
    writeFileSync(
      operations,
      JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [0, 1, 2, 4], importOrder: [] }])
    );
    const original = await import(pathToFileURL(entry));
    assert.equal(original.alias, 32);
    assert.equal(await original.result, 34);
    execFileSync(process.env.MACHINE_EXCHANGE, [entry, "alias"]);
    const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
      encoding: "utf8",
    });
    assert.equal(run.status, 0, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
    const candidate = await import(pathToFileURL(path.join(out, "entry.mjs")));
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
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-tdz-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, aliasSource("const"));
  const original = await import(pathToFileURL(entry));
  assert.equal(await original.result, 34);
  // With seed first, the reached-state proof still works for a lexical source.
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "lexical"]);
  // Leave seed behind: the alias now reads an uninitialized binding.
  writeFileSync(
    operations,
    JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [0, 1, 4], importOrder: ["entry.mjs"] }])
  );
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
    encoding: "utf8",
  });
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("move a constant call and a live alias past independent markers after suspension", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-call-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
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
    export const answer = make();`
  );
  writeFileSync(
    operations,
    JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [0, 1, 2, 3, 5, 7], importOrder: [] }])
  );
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "constant"]);
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
    encoding: "utf8",
  });
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.result, 42);
    assert.deepEqual([api.answer, api.alias, api.spare, api.marker], [8, 32, "spare", "ready"]);
  }
});

test("refuse a callee that would read the crossed marker in its TDZ", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-capture-"));
  const entry = path.join(root, "entry.mjs");
  const control = path.join(root, "control.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  const prefix = `
    export async function start() { return await Promise.resolve(2); }
    export const result = start();
    function make() { return marker; }`;
  const marker = 'export const marker = "ready";';
  const call = "export const answer = make();";
  writeFileSync(entry, prefix + marker + call);
  writeFileSync(control, prefix + call + marker);
  assert.equal((await import(pathToFileURL(entry))).answer, "ready");
  await assert.rejects(import(pathToFileURL(control)), ReferenceError);
  writeFileSync(
    operations,
    JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [0, 1, 2, 4], importOrder: ["entry.mjs"] }])
  );
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
    encoding: "utf8",
  });
  assert.equal(run.status, 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.status, "rejected");
  assert.ok(verdict.refusal.scheduleFailure);
  assert.equal(existsSync(out), false);
});

test("exchange two independent aliases while an async consumer is suspended", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-pair-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    `
    export async function start() {
      const delta = await Promise.resolve(2);
      return a + b + delta;
    }
    export const result = start();
    export var first = 32;
    export var second = 8;
    export const a = first;
    export const b = second;`
  );
  writeFileSync(
    operations,
    JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [0, 1, 2, 3, 5], importOrder: ["entry.mjs"] }])
  );
  execFileSync(process.env.MACHINE_EXCHANGE, [entry, "pair"]);
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
    encoding: "utf8",
  });
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.result, 42);
    assert.deepEqual([api.a, api.b], [32, 8]);
  }
});
