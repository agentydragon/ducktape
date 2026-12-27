import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { copyFileSync, cpSync, existsSync, readdirSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import path from "node:path";
import { createInterface } from "node:readline";
import { test } from "node:test";
import { runDebundle, standardBuiltins } from "../../check_move.mjs";

const root = path.join(process.env.TEST_TMPDIR, "relay");
const entry = path.join(root, "entry.mjs");
const spec = path.join(root, "config.yaml");
const modules = path.join(root, "modules");
const chunks = ["main=entry.mjs", "relay=relay.mjs", "provider=provider.mjs"];

function coldTrial({ manifest, chunks }, status, flags = []) {
  const args = [
    "--equivalence-only",
    ...flags,
    "--trial-only",
    "--spec-config",
    spec,
    "--modules-root",
    modules,
    ...(manifest ? ["--modules-manifest", manifest] : []),
    ...chunks.flatMap((chunk) => ["--chunk", chunk]),
    entry,
  ];
  const result = runDebundle(args);
  assert.equal(result.status, status === "provisional" ? 0 : 1, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, status);
  return verdict;
}

async function startSession(t, flags = [], sessionEntry = entry) {
  const child = spawn(process.env.DEBUNDLE, [...flags, "--repl", sessionEntry], {
    env: { ...process.env, DEBUNDLE_PROFILE: "1" },
  });
  t.after(() => child.kill());
  const closed = once(child, "close");
  let stderr = "";
  child.stderr.setEncoding("utf8").on("data", (data) => (stderr += data));
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]();

  async function receive() {
    const line = await lines.next();
    assert.ok(!line.done, "Unexpected EOF: " + stderr);
    return JSON.parse(line.value);
  }

  // Wait for each flushed reply before sending more input or closing stdin.
  const ready = await receive();
  assert.equal(ready.event, "ready", JSON.stringify(ready));
  assert.equal(ready.version, 1);
  const { snapshot } = ready;
  assert.equal(typeof snapshot, "string");
  assert.ok(snapshot.length > 0);

  async function send(row, status) {
    child.stdin.write((typeof row === "string" ? row : JSON.stringify(row)) + "\n");
    const result = await receive();
    assert.equal(result.event, "result");
    assert.equal(result.snapshot, snapshot);
    if (typeof row !== "string") assert.equal(result.id, typeof row.id === "string" ? row.id : null);
    assert.equal(result.status, status, JSON.stringify(result));
    if (status === "error") {
      assert.equal(typeof result.reason, "string");
      assert.equal(result.verdict, undefined);
    }
    return result.verdict;
  }

  async function finish() {
    child.stdin.end();
    assert.deepEqual(await closed, [0, null], stderr);
    assert.ok((await lines.next()).done, "Unexpected extra stdout");
    assert.equal(stderr.match(/debundle-profile parse /g)?.length, 1, stderr);
    assert.equal(stderr.match(/debundle-profile discover /g)?.length, 1, stderr);
    assert.equal(stderr.match(/debundle-profile schedule_link /g)?.length, 1, stderr);
    assert.doesNotMatch(stderr, /debundle-profile (startup|publish) /);
  }

  return { snapshot, send, finish };
}

test(
  "interactive layout trials recover from errors and match fresh checks on the loaded graph",
  { timeout: 30000 },
  async (t) => {
    cpSync(path.join(import.meta.dirname, "../../fixtures/bindings_class_relay"), root, {
      recursive: true,
      dereference: true,
    });
    const first = await startSession(t);
    const request = { op: "try", snapshot: first.snapshot, spec, modules, chunks };
    // Edit the same spec in place between rows. A refused write must leave the original live imports intact.
    writeFileSync(spec, readFileSync(path.join(root, "read.yaml")));
    const read = coldTrial(request, "provisional");
    assert.deepEqual(await first.send({ ...request, id: "read" }, "provisional"), read);
    writeFileSync(spec, readFileSync(path.join(root, "write.yaml")));
    const write = coldTrial(request, "rejected");
    assert.match(write.reason, /assignment to imported binding/);
    assert.deepEqual(await first.send({ ...request, id: "write" }, "rejected"), write);
    writeFileSync(spec, readFileSync(path.join(root, "read.yaml")));
    const duplicate = { ...request, id: "duplicate", chunks: [...chunks, chunks[0]] };
    const refused = coldTrial(duplicate, "rejected");
    assert.match(refused.reason, /chunk main is bound twice/);
    assert.deepEqual(await first.send(duplicate, "rejected"), refused);
    assert.deepEqual(await first.send({ ...request, id: "retry" }, "provisional"), read);

    await first.send("{", "error");
    await first.send({ ...request, id: "unknown", op: "publish" }, "error");
    await first.send({ ...request, id: "malformed", chunks: 1 }, "error");
    await first.send({ ...request, id: 7 }, "error");
    await first.send({ ...request, id: "override", entry: path.join(root, "provider.mjs") }, "error");

    writeFileSync(spec, readFileSync(path.join(root, "whole.yaml")));
    const manifest = path.join(root, "selectors.json");
    writeFileSync(manifest, JSON.stringify([path.join(modules, "whole", "owner.yaml")]));
    // Discovery would also load this overlapping selector. The manifest must be authoritative.
    copyFileSync(path.join(modules, "read", "owner.yaml"), path.join(modules, "whole", "extra.yaml"));
    const whole = { ...request, id: "whole", manifest, chunks: chunks.toReversed() };
    const expected = coldTrial(whole, "provisional");
    assert.deepEqual(await first.send(whole, "provisional"), expected);
    await first.finish();

    const flags = ["--renames=on"];
    const renamed = coldTrial(whole, "provisional", flags);
    const second = await startSession(t, flags);
    assert.notEqual(second.snapshot, first.snapshot);
    // The dependency was loaded before ready. Editing it cannot mix new source into this session.
    const provider = path.join(root, "provider.mjs");
    unlinkSync(provider);
    writeFileSync(provider, "export {};\n");
    coldTrial(whole, "rejected", flags);
    await second.send(whole, "error");
    assert.deepEqual(await second.send({ ...whole, snapshot: second.snapshot, id: "again" }, "provisional"), renamed);
    await second.finish();
  }
);

test("a missing entry fails before the REPL advertises a snapshot", () => {
  const result = runDebundle(["--repl", path.join(root, "missing.mjs")]);
  assert.equal(result.status, 1, result.stderr);
  assert.equal(result.stdout, "");
  assert.match(result.stderr, /missing\.mjs/);
});

function snapshotTree(directory) {
  const result = [];
  function visit(current, prefix = "") {
    for (const item of readdirSync(current, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
      const name = prefix ? `${prefix}/${item.name}` : item.name;
      const fullPath = path.join(current, item.name);
      if (item.isDirectory()) visit(fullPath, name);
      else result.push([name, readFileSync(fullPath).toString("base64")]);
    }
  }
  visit(directory);
  return result;
}

test(
  "REPL pins imports and dependencies and repeated errors leave the input tree unchanged",
  { timeout: 30000 },
  async (t) => {
    const pinnedRoot = path.join(process.env.TEST_TMPDIR, "pinned");
    const pinnedEntry = path.join(pinnedRoot, "entry.mjs");
    const pinnedSpec = path.join(pinnedRoot, "config.yaml");
    const pinnedModules = path.join(pinnedRoot, "modules");
    const lateModule = path.join(pinnedRoot, "late.mjs");
    cpSync(path.join(import.meta.dirname, "../../fixtures/bindings_class_relay"), pinnedRoot, {
      recursive: true,
      dereference: true,
    });
    writeFileSync(pinnedSpec, readFileSync(path.join(pinnedRoot, "read.yaml")));

    const session = await startSession(t, [], pinnedEntry);
    const request = {
      op: "try",
      snapshot: session.snapshot,
      spec: pinnedSpec,
      modules: pinnedModules,
      chunks,
    };
    assert.equal(existsSync(lateModule), false);
    const baseline = await session.send({ ...request, id: "baseline" }, "provisional");

    writeFileSync(pinnedEntry, `${readFileSync(pinnedEntry, "utf8")}\nimport "./late.mjs";\n`);
    writeFileSync(lateModule, "export {};\n");
    const beforeTrials = snapshotTree(process.env.TEST_TMPDIR);
    const attemptedNewDependency = await session.send(
      { ...request, id: "new-dependency", chunks: ["main=entry.mjs", "relay=late.mjs", "provider=provider.mjs"] },
      "rejected"
    );
    assert.match(attemptedNewDependency.reason, /not reached from the entry/);

    for (let i = 0; i < 20; i++) await session.send("{", "error");
    for (let i = 1; i <= 120; i++) {
      assert.deepEqual(await session.send({ ...request, id: `repeat-${i}` }, "provisional"), baseline);
    }
    await session.finish();
    assert.deepEqual(snapshotTree(process.env.TEST_TMPDIR), beforeTrials);
  }
);

test("a host section before --repl applies to every trial and is listed", { timeout: 30000 }, async (t) => {
  const assumedRoot = path.join(process.env.TEST_TMPDIR, "assumed");
  cpSync(path.join(import.meta.dirname, "../../fixtures/captures_after_host"), assumedRoot, {
    recursive: true,
    dereference: true,
  });
  const assumedEntry = path.join(assumedRoot, "assumed.mjs");
  // Reading the global Math could run code that sees `start`, unless a promise rules that out.
  writeFileSync(assumedEntry, "const angle = Math.PI / 12; const start = 5; export { start, angle };");
  const layout = path.join(assumedRoot, "assumed.yaml");
  writeFileSync(
    layout,
    readFileSync(layout, "utf8")
      .replace("[angle, start]", "[start, angle]")
      .replace("{ module: angle }, { module: start }", "{ module: start }, { module: angle }")
  );
  for (const [flags, status, promises] of [
    [[], "rejected", undefined],
    [standardBuiltins, "provisional", ["ecmascript", "native_object_freeze", "ecmascript_global"]],
  ]) {
    const session = await startSession(t, flags, assumedEntry);
    const manifest = path.join(assumedRoot, "selectors.json");
    writeFileSync(
      manifest,
      JSON.stringify(["angle", "start"].map((name) => path.join(assumedRoot, "modules", `${name}.yaml`)))
    );
    const verdict = await session.send(
      {
        id: status,
        op: "try",
        snapshot: session.snapshot,
        spec: layout,
        modules: path.join(assumedRoot, "modules"),
        manifest,
        chunks: ["main=assumed.mjs"],
      },
      status
    );
    assert.deepEqual(
      verdict.hostPromises?.filter((row) => !row.impliedBy).map((row) => row.id),
      promises
    );
    await session.finish();
  }
});
