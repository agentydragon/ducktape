import assert from "node:assert/strict";
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { afterEach, test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/callback_registration");
const tmp = process.env.TEST_TMPDIR;
const entries = ["host.mjs", "counter.mjs", "register.mjs", "advance.mjs"];
const earlyWrite = ["host.mjs", "counter.mjs", "advance.mjs", "register.mjs"];

function splitEntry(order, expectedExit, sourceRoot = fixture) {
  const source = readFileSync(path.join(sourceRoot, "entry.mjs"), "utf8");
  const moduleOrder = order.filter((name) => name === "register.mjs" || name === "advance.mjs");
  const requests = [{ chunk: "host" }, { chunk: "counter" }, ...moduleOrder.map((name) => name.slice(0, -4))];
  return runSelectorSpec({
    source,
    files: {
      "host.mjs": readFileSync(path.join(sourceRoot, "host.mjs"), "utf8"),
      "counter.mjs": readFileSync(path.join(sourceRoot, "counter.mjs"), "utf8"),
    },
    chunks: [
      { name: "host", file: "host.mjs" },
      { name: "counter", file: "counter.mjs" },
    ],
    owners: [
      {
        name: "register",
        sourceMatches: [{ match: "register(read);", claimStatement: true }],
        imports: [{ chunk: "host" }, { chunk: "counter" }],
      },
      {
        name: "advance",
        sourceMatches: [{ match: "advance();", claimStatement: true }],
        imports: [{ chunk: "counter" }],
      },
    ],
    entryImports: requests,
    importOrder: moduleOrder.map((name) => name.slice(0, -4)),
    mode: sourceRoot === fixture ? "equivalence_only" : "certified_startup",
    expectedExit,
  });
}

function splitTdz(expectedExit, moveRegistration = true) {
  const source = readFileSync(path.join(fixture, "tdz.mjs"), "utf8");
  return runSelectorSpec({
    entry: "tdz.mjs",
    source,
    files: { "host.mjs": readFileSync(path.join(fixture, "host.mjs"), "utf8") },
    chunks: [{ name: "host", file: "host.mjs" }],
    host: { builtins: ["ecmascript"] },
    owners: [
      {
        name: "reader",
        bindings: ["read", "value"],
        sourceMatches: moveRegistration ? [{ match: "register(read);", claimStatement: true }] : [],
        imports: [{ chunk: "host" }],
      },
    ],
    entryImports: [{ chunk: "host" }, "reader"],
    importOrder: ["reader"],
    mode: "equivalence_only",
    expectedExit,
  });
}

function splitInterleaved(expectedExit, order = ["save-first", "save-second"]) {
  const source = readFileSync(path.join(fixture, "interleaved.mjs"), "utf8");
  return runSelectorSpec({
    entry: "interleaved.mjs",
    source,
    files: {
      "host.mjs": readFileSync(path.join(fixture, "host.mjs"), "utf8"),
      "pair.mjs": readFileSync(path.join(fixture, "pair.mjs"), "utf8"),
    },
    chunks: [
      { name: "host", file: "host.mjs" },
      { name: "pair", file: "pair.mjs" },
    ],
    owners: [
      {
        name: "save-first",
        sourceMatches: [{ match: 'save("first", first);', claimStatement: true }],
        imports: [{ chunk: "host" }, { chunk: "pair" }],
      },
      {
        name: "save-second",
        sourceMatches: [{ match: 'save("second", second);', claimStatement: true }],
        imports: [{ chunk: "host" }, { chunk: "pair" }],
      },
    ],
    entryImports: [{ chunk: "host" }, { chunk: "pair" }, ...order],
    importOrder: order,
    expectedExit,
  });
}

async function fresh(tree, mode) {
  // Give each run fresh module cells, including after a failed import.
  const dir = mkdtempSync(path.join(tmp, `${mode}-`));
  cpSync(tree, dir, { recursive: true, dereference: true });
  const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
  globalThis.registrationMode = mode;
  return { dir, host };
}

async function observe(tree, mode) {
  const { dir, host } = await fresh(tree, mode);
  const startup = import(pathToFileURL(path.join(dir, "entry.mjs")));
  if (mode === "throw") await assert.rejects(startup, { name: "Error", message: "registration failed" });
  else await startup;
  const { read } = await import(pathToFileURL(path.join(dir, "counter.mjs")));
  assert.equal(host.retained, read);
  return { immediate: host.immediate, after: host.retained() };
}

afterEach(() => {
  delete globalThis.registrationMode;
});

test("a known deferred registration lets the write run first", async () => {
  const sourceRoot = mkdtempSync(path.join(tmp, "deferred-source-"));
  cpSync(fixture, sourceRoot, { recursive: true, dereference: true });
  const host = path.join(sourceRoot, "host.mjs");
  writeFileSync(host, readFileSync(host, "utf8").replace("globalThis.registrationMode", '"later"'));
  const { entry, out, verdict } = splitEntry(earlyWrite, 0, sourceRoot);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(await observe(out, "now"), await observe(path.dirname(entry), "now"));
});

test("an external mode can expose a write moved ahead of callback registration", async () => {
  const { out, verdict } = splitEntry(entries, 0);
  assert.equal(verdict.guarantee, "all_outcomes");
  const refused = splitEntry(earlyWrite, 1);
  assert.ok(refused.verdict.refusal.scheduleFailure, refused.verdict.reason);

  // Run the refused order using the actual emitted workers. Only the entry's bare imports change.
  const mutant = path.join(tmp, "mutant");
  cpSync(out, mutant, { recursive: true });
  writeFileSync(
    path.join(mutant, "entry.mjs"),
    ["host.mjs", "counter.mjs", "main/advance.mjs", "main/register.mjs"].map((file) => `import "./${file}";\n`).join("")
  );

  for (const [mode, expected, reordered] of [
    ["later", { immediate: undefined, after: 1 }, { immediate: undefined, after: 1 }],
    ["now", { immediate: 0, after: 1 }, { immediate: 1, after: 1 }],
    // Both startups succeed and the synchronous callback returns 7 in both.
    // Only the retained call reveals which write happened last.
    ["write", { immediate: 7, after: 8 }, { immediate: 7, after: 7 }],
    ["throw", { immediate: undefined, after: 0 }, { immediate: undefined, after: 1 }],
  ]) {
    assert.deepEqual(await observe(fixture, mode), expected, `original: ${mode}`);
    assert.deepEqual(await observe(out, mode), expected, `split: ${mode}`);
    assert.deepEqual(await observe(mutant, mode), reordered, `early write: ${mode}`);
  }
});

test("reentry before let initialization throws through the same retained reader", async () => {
  const { out, verdict } = splitTdz(0);
  assert.equal(verdict.guarantee, "all_outcomes");
  const refused = splitTdz(1, false);
  assert.ok(refused.verdict.refusal.scheduleFailure, refused.verdict.reason);

  // Advance only the let in the emitted worker. A later delivery alone misses the change.
  const mutant = path.join(tmp, "early-let");
  cpSync(out, mutant, { recursive: true });
  const worker = path.join(mutant, "main/reader.mjs");
  const code = readFileSync(worker, "utf8");
  const originalOrder = /register\(read\);\s*let value = false;/;
  assert.match(code, originalOrder);
  writeFileSync(worker, code.replace(originalOrder, "let value = false;\nregister(read);"));

  for (const tree of [fixture, out, mutant]) {
    for (const mode of ["later", "catch", "now"]) {
      const { dir, host } = await fresh(tree, mode);
      const startup = import(pathToFileURL(path.join(dir, tree === fixture ? "tdz.mjs" : "tdz.mjs")));
      if (mode === "now" && tree !== mutant) {
        await assert.rejects(startup, ReferenceError);
        assert.throws(() => host.retained(), ReferenceError);
        continue;
      }
      const { read } = await startup;
      assert.equal(host.retained, read);
      assert.equal(host.retained(), false);
      assert.equal(host.immediate, mode === "later" ? undefined : tree === mutant ? false : "ReferenceError");
    }
  }
});

test("two retained slots expose the middle write even when every callback returns the same value", async () => {
  const { out, verdict } = splitInterleaved(0);
  assert.equal(verdict.guarantee, "all_outcomes");
  const reversed = ["save-second", "save-first"];
  const refused = splitInterleaved(1, reversed);
  assert.ok(refused.verdict.refusal.scheduleFailure, refused.verdict.reason);

  async function start(tree, order) {
    const { dir, host } = await fresh(tree, "slots");
    const entry = path.join(dir, "interleaved.mjs");
    if (order) {
      const isSplit = tree !== fixture;
      writeFileSync(
        entry,
        ["host.mjs", "pair.mjs", ...order]
          .map((file) => {
            const pathName =
              file === "host.mjs" || file === "pair.mjs" ? file : isSplit ? `main/${file}.mjs` : `${file}.mjs`;
            return `import "./${pathName}";\n`;
          })
          .join("")
      );
    }
    await import(pathToFileURL(entry));
    const pair = await import(pathToFileURL(path.join(dir, "pair.mjs")));
    assert.equal(host.saved.length, 2);
    assert.equal(pair.live, false);
    return { pair, saved: host.saved };
  }

  function history(pair, [a, b]) {
    return [a, b, a].map((callback) => [callback(), pair.live]);
  }
  for (const tree of [fixture, out]) {
    const { pair, saved } = await start(tree);
    const [a, b] = saved;
    assert.equal(a, pair.first);
    assert.equal(b, pair.second);
    assert.deepEqual(history(pair, saved), [
      ["written", true],
      ["written", false],
      ["written", true],
    ]);
    assert.throws(
      () => b(true),
      (error) => error === pair.failure
    );
    assert.equal(pair.live, false);
    assert.equal(a(), "written");
    assert.equal(pair.live, true);
  }
  // Save the first callback twice in the emitted code. Startup, all three
  // return values and the final cell agree. Only the middle write differs.
  const alias = path.join(tmp, "alias");
  cpSync(out, alias, { recursive: true });
  const worker = path.join(alias, "main/save-second.mjs");
  const code = readFileSync(worker, "utf8");
  assert.match(code, /save\("second", second\)/);
  writeFileSync(worker, code.replace(/\bsecond\b/g, "first"));
  const wrong = await start(alias);
  assert.equal(wrong.saved[0], wrong.saved[1]);
  assert.deepEqual(history(wrong.pair, wrong.saved), [
    ["written", true],
    ["written", true],
    ["written", true],
  ]);

  const mutant = await start(out, reversed);
  assert.deepEqual(history(mutant.pair, mutant.saved), [
    ["written", false],
    ["written", true],
    ["written", false],
  ]);
});
