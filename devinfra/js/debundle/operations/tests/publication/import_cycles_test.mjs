import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";

const fixtures = path.join(import.meta.dirname, "../../fixtures", "import_cycles");
const tmp = process.env.TEST_TMPDIR;

/** `edit` may change the copied input before the split. */
function split(name, run = name, edit = () => {}, source = "entry.mjs", flags = []) {
  const input = path.join(tmp, `${run}-input`);
  cpSync(path.join(fixtures, name), input, { recursive: true, dereference: true });
  cpSync(path.join(fixtures, "log.mjs"), path.join(input, "log.mjs"));
  edit(input);
  const out = path.join(tmp, `${run}-out`);
  const result = spawnSync(
    process.env.OPERATIONS,
    [...flags, path.join(input, source), path.join(input, "operations.json"), out],
    { encoding: "utf8" }
  );
  return { input, out, result };
}

// Runs `entry.mjs` and prints the lines each fixture records in its leaf `log.mjs`.
const execute = (tree) =>
  execFileSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      "await import(process.argv[1]); const { log } = await import(process.argv[2]); for (const line of log) console.log(line);",
      pathToFileURL(path.join(tree, "entry.mjs")).href,
      pathToFileURL(path.join(tree, "log.mjs")).href,
    ],
    { encoding: "utf8" }
  );

function assertCertified(result) {
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return verdict;
}

for (const [name, modules, output] of [
  // An original cycle of hoisted functions, split twice; each worker joins the cycle.
  ["hoisted", ["entry.mjs", "log.mjs", "odd-impl.mjs", "odd.mjs", "parity.mjs"], "odd true\nentry 4 true\n"],
  // The worker's arrow reads the entry's `const` only when called, after it is initialized.
  ["lazy_const", ["describe.mjs", "entry.mjs", "log.mjs"], "items: 3\n"],
  // Moving the factory is safe: the entry calls it after assigning Point.
  ["constructor", ["entry.mjs", "factory.mjs", "log.mjs"], "true\n"],
  // The facade pattern: move the entry body into `main.mjs`, whose exports are
  // free, then peel from it. The cycle joins two workers.
  ["facade", ["describe.mjs", "entry.mjs", "log.mjs", "main.mjs"], "items: 3\n"],
]) {
  test(`accept the ${name} import cycle with the original Node behaviour`, () => {
    const { input, out, result } = split(name);
    assert.deepEqual(assertCertified(result).modules.sort(), modules);
    assert.equal(execute(input), output);
    assert.equal(execute(out), output);
  });
}

test("a moved function observes the same binding from either root of a cycle", () => {
  const { input, out, result } = split("cycle_root");
  assert.deepEqual(assertCertified(result).modules.sort(), ["entry.mjs", "log.mjs", "reader.mjs", "state.mjs"]);
  for (const tree of [input, out]) {
    assert.equal(execute(tree), "ready ready\n");
    // Starting at state instead runs the snapshot before value is initialized.
    const early = spawnSync(process.execPath, [path.join(tree, "state.mjs")], { encoding: "utf8" });
    assert.equal(early.status, 1, early.stderr);
    assert.match(early.stderr, /ReferenceError: Cannot access 'value' before initialization/);
  }
});

test("refuse a cycle that silently snapshots a hoisted var before assignment", async () => {
  // Unlike a const read, this completes normally but captures undefined.
  const { out, result } = split("snapshot");
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.equal(JSON.parse(result.stdout).status, "rejected");
  assert.equal(existsSync(out), false);

  const safe = split("snapshot", "with-initializer", (input) =>
    writeFileSync(
      path.join(input, "operations.json"),
      JSON.stringify([
        {
          source: "entry.mjs",
          target: "snapshot.mjs",
          units: [0, 1],
          importOrder: [],
          imports: { "entry.mjs": ["snapshot.mjs"] },
        },
      ])
    )
  );
  assert.equal(safe.result.status, 0, safe.result.stdout + safe.result.stderr);
  const { value, snapshot } = await import(path.join(safe.out, "entry.mjs"));
  assert.equal(value, 1);
  assert.equal(snapshot.value, value);
});

test("refuse a cycle that would read a const before its initialization", () => {
  // The worker runs before the entry, so its top-level read of `base` would throw.
  const { out, result } = split("early_read");
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /operation 1: .*(throw ahead|source order)/);
  assert.equal(existsSync(out), false);
});

test("refuse moving the factory call before its var constructor is assigned", () => {
  const { out, result } = split("constructor", "eager-call", (input) =>
    writeFileSync(
      path.join(input, "operations.json"),
      JSON.stringify([
        {
          source: "entry.mjs",
          target: "factory.mjs",
          units: [1, 3],
          importOrder: ["entry.mjs"],
          imports: { "entry.mjs": ["log.mjs", "factory.mjs"] },
        },
      ])
    )
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /operation 1: .*(throw ahead|source order)/);
  assert.equal(existsSync(out), false);
});

test("refuse a lazy read of a binding the entry does not export", () => {
  // Without the facade, the entry would have to export its private `label`.
  const { out, result } = split("facade", "private-lazy", (input) =>
    writeFileSync(
      path.join(input, "operations.json"),
      JSON.stringify([
        {
          source: "entry.mjs",
          target: "describe.mjs",
          units: [1],
          importOrder: ["entry.mjs"],
          imports: { "entry.mjs": ["log.mjs", "describe.mjs"] },
        },
      ])
    )
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /operation 1: entry exports do not resolve to the same live cells/);
  assert.equal(existsSync(out), false);
});

test("keep the public facade and use a private live import across startup phases", () => {
  // The startup catch reads `error.name` of an engine ReferenceError, where the
  // reference run stops, so only the layout proof is checked.
  const { input, out, result } = split("partial_facade", undefined, undefined, undefined, ["--placement-only"]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "log.mjs", "reader.mjs", "startup.mjs"]);
  assert.match(readFileSync(path.join(out, "reader.mjs"), "utf8"), /import\s*\{\s*value\s*\} from "\.\/startup\.mjs"/);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /log\.push\(\["retained", read\(\)\]\.join\(" "\)\)/);

  const consumer = path.join(input, "consumer.mjs");
  const emittedConsumer = path.join(out, "consumer.mjs");
  cpSync(consumer, emittedConsumer);
  const run = (file) => execFileSync(process.execPath, [file], { encoding: "utf8" });
  const original = run(consumer);
  assert.equal(original, "ReferenceError\nretained 1\nbump,read,readAlias true 1\n2 2\n");
  assert.equal(run(emittedConsumer), original);
});

test("refuse a private provider that would initialize before a retained TDZ read", () => {
  const { out, result } = split("partial_facade", "early-private-provider", (input) => {
    const operationPath = path.join(input, "operations.json");
    const [batch] = JSON.parse(readFileSync(operationPath, "utf8"));
    batch.moves[0].units = [3, 4];
    writeFileSync(operationPath, JSON.stringify([batch]));
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.match(verdict.reason, /move changes executable source order/);
  assert.equal(verdict.refusal.scheduleFailure.regionWitness.pivotUnit, 3);
  assert.equal(existsSync(out), false);
});

test("refuse a private reader that would expand another original module's namespace", () => {
  const { out, result } = split(
    "partial_facade",
    "extra-dependency-export",
    (input) => {
      writeFileSync(path.join(input, "driver.mjs"), 'import { read } from "./entry.mjs"; export { read };\n');
      const operationPath = path.join(input, "operations.json");
      const [batch] = JSON.parse(readFileSync(operationPath, "utf8"));
      const reader = { ...batch.moves[1], importOrder: ["entry.mjs"] };
      writeFileSync(
        operationPath,
        JSON.stringify([
          {
            op: "batch",
            imports: { "entry.mjs": ["log.mjs", "reader.mjs"], "driver.mjs": ["entry.mjs"] },
            moves: [reader],
          },
        ])
      );
    },
    "driver.mjs"
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(
    JSON.parse(result.stdout).reason,
    /entry\.mjs: entry exports resolve to different linked cells; extra 1: "value"/
  );
  assert.equal(existsSync(out), false);
});

test("refuse a top-level await in a cycle, whose asynchronous order the model omits", () => {
  const { out, result } = split("hoisted", "top-level-await", (input) => {
    const odd = path.join(input, "odd.mjs");
    writeFileSync(odd, readFileSync(odd, "utf8") + "await 0;\n");
  });
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(JSON.parse(result.stdout).reason, /await/);
  assert.equal(existsSync(out), false);
});
