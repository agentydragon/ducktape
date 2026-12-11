import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { runInNewContext } from "node:vm";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { dump } from "../frontend/parser.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "stable_member_read");
const host = path.join(import.meta.dirname, "fixtures", "computed_initializer", "host.mjs");

function run(args, expectedExit) {
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...args], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return JSON.parse(result.stdout);
}

test("move reads of a record literal's own data properties ahead of a host call", () => {
  const out = path.join(process.env.TEST_TMPDIR, "stable-member-read");
  const verdict = run([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], 0);
  assert.equal(verdict.status, "accepted");
  const consumer = path.join(fixture, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, {
    output:
      '["sizes"]\n2 1 3 {"small":1,"large":2} {"thin":100,"bold":1000}\n' + 'dark true null undefined dark {"ink":1}\n',
    exports: {},
  });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
});

function checkMove(source, units, expectedExit, args = []) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reads-"));
  const ast = path.join(tmp, "input.json");
  const operation = path.join(tmp, "move.json");
  writeFileSync(ast, JSON.stringify(dump(source)));
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  return run([...args, ast, operation], expectedExit);
}

test("an opaque call can replace Object.defineProperty before its capture", () => {
  const source = "report(0); var defineProperty = Object.defineProperty;";
  assert.match(checkMove(source, [1], 1, ["--host-promise", "ecmascript"]).reason, /Object.defineProperty capture/);

  const withoutPromise = checkMove(source, [1], 1);
  assert.equal(withoutPromise.status, "rejected");

  const unrelatedPromise = checkMove(source, [1], 1, ["--host-promise", "object-prototype-own-absent:defineProperty"]);
  assert.equal(unrelatedPromise.status, "rejected");
});

test("an aliased write cannot cross the capture in either direction", () => {
  const alias = "var receiver = Object;";
  const write = 'receiver["defineProperty"] = () => 7;';
  const capture = "var saved = Object.defineProperty;";
  for (const [source, units] of [
    [[alias, write, capture], [2]],
    [
      [alias, capture, write],
      [0, 2],
    ],
  ]) {
    const verdict = checkMove(source.join("\n"), units, 1, ["--host-promise", "ecmascript"]);
    assert.match(verdict.reason, /Object\.defineProperty capture/);
  }
});

test("a literal initializer can cross the capture", () => {
  const source = "const marker = 1; var saved = Object.defineProperty; export { marker, saved };";
  assert.equal(checkMove(source, [1], 0, ["--host-promise", "ecmascript"]).status, "accepted");
});

test("a fresh record can move without assuming the method is stable", () => {
  const source = "var saved = Object.defineProperty; const record = { size: 1 }; export { record, saved };";
  assert.equal(checkMove(source, [1], 0).status, "accepted");
});

test("the stable Object.defineProperty read promise does not make calls pure", () => {
  const source = 'const target = {}; report(target); Object.defineProperty(target, "key", { value: 1 });';
  const verdict = checkMove(source, [0, 2], 1, ["--host-promise", "ecmascript"]);
  assert.equal(verdict.status, "rejected");
});

test("without the promise, an accessor makes the property read observably reorderable", () => {
  const events = (source) => {
    const result = [];
    runInNewContext(
      `
        const nativeDefineProperty = Object.defineProperty;
        nativeDefineProperty(Object, "defineProperty", {
          configurable: true,
          get() {
            events.push("lookup");
            return nativeDefineProperty;
          },
        });
        function report() {
          events.push("report");
        }
        ${source}
      `,
      { events: result }
    );
    return result;
  };

  assert.deepEqual(events("report(); const defineProperty = Object.defineProperty;"), ["report", "lookup"]);
  assert.deepEqual(events("const defineProperty = Object.defineProperty; report();"), ["lookup", "report"]);
});

// Each case moves the record and the read `chosen` past `report`. The record
// is allocation-only, so the read is what the check judges.
const read = "var chosen = sizes.large; export { chosen };";

const accepted = {
  "a Number field": "{ small: 1, large: 2 }",
  "a string field": '{ small: 1, large: "wide" }',
  "a boolean field": "{ small: 1, large: false }",
  "a null field": "{ large: null }",
  "an undefined field": "{ large: undefined }",
  // Fields that are not primitive literals get no fact but may sit beside the read one.
  "a mixed record": '{ small: { inner: 1 }, large: "wide", pick: () => sizes.small }',
};

for (const [name, record] of Object.entries(accepted)) {
  test(`move a record and its read past a host call: ${name}`, () => {
    assert.equal(checkMove(`report(0); var sizes = ${record}; ${read}`, [1, 2], 0).status, "accepted");
  });
}

const refused = {
  // Moving the read ahead of the write would read 2 instead of 3.
  "a write between the record and the read": "var sizes = { small: 1, large: 2 }; sizes.large = 3;",
  // `large` would come from `Object.prototype`, which the host may change.
  "a missing key": "var sizes = { small: 1 };",
  // The nested record is a fresh object, which no stand-in reproduces.
  "a non-primitive field": "var sizes = { large: { inner: 2 } };",
};

for (const [name, record] of Object.entries(refused)) {
  test(`refuse a member read after ${name}`, () => {
    const units = name.startsWith("a write") ? [1, 3] : [1, 2];
    const verdict = checkMove(`report(0); ${record} ${read}`, units, 1);
    assert.match(verdict.reason, new RegExp(`unit ${units[1]} is not a local allocating declaration`));
  });
}

test("move a missing property read under the matching prototype-key promise", () => {
  const source = `report(0); var sizes = { small: 1 }; ${read}`;
  const promise = ["--host-promise", "object-prototype-own-absent:large"];
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "absent-field-"));
  const entry = path.join(dir, "entry.mjs");
  const operation = path.join(dir, "move.json");
  const out = path.join(dir, "split");
  writeFileSync(entry, source + " export const missing = chosen === undefined;");
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units: [1, 2] }]));
  assert.equal(run([...promise, entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original.exports, { missing: true });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
  assert.equal(
    checkMove(source, [1, 2], 1, ["--host-promise", "object-prototype-own-absent:other"]).status,
    "rejected"
  );
});

test("a prototype-key promise cannot hide an own field or a custom prototype", () => {
  for (const fields of [
    "small: 1, get large() { throw 1; }",
    "small: 1, large: () => 2",
    "small: 1, large: { inner: 2 }",
    "small: 1, __proto__: { get large() { throw 1; } }",
  ]) {
    const source = `report(0); var sizes = { ${fields} }; ${read}`;
    assert.equal(
      checkMove(source, [1, 2], 1, ["--host-promise", "object-prototype-own-absent:large"]).status,
      "rejected"
    );
  }
});

// A getter record is not allocation-only, so the record itself cannot run
// ahead and the read never reaches the projection.
test("refuse a getter record ahead of a host call", () => {
  const source = `report(0); var sizes = { get large() { report(1); return 2; } }; ${read}`;
  assert.match(checkMove(source, [1, 2], 1).reason, /unit 1 may throw ahead/);
});

// `SIDE_RESIZING_THRESHOLD = 2 * DEFAULT_TRANSFORM_HANDLE_SPACING`: the
// projection replaces a read of a known Number binding by its value.
const scaled = "var threshold = 2 * spacing; export { threshold };";

test("move Number arithmetic over a known binding past a host call", () => {
  assert.equal(checkMove(`report(0); var spacing = 2; ${scaled}`, [1, 2], 0).status, "accepted");
});

test("move Number arithmetic when a retained read projects in only one schedule", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "align-prefix-"));
  const entry = path.join(tmp, "entry.mjs");
  const operation = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    [
      'const options = { label: "short" };',
      "const label = options.label;",
      "const angle = Math.PI;",
      "const spacing = 3;",
      "const threshold = 2 * spacing;",
      "export { angle, label, threshold };",
    ].join("\n")
  );
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "constants.mjs", units: [0, 2, 3, 4] }]));
  assert.equal(run(["--host-promise", "ecmascript", entry, operation, out], 0).status, "accepted");
  const expected = { output: "", exports: { angle: Math.PI, label: "short", threshold: 6 } };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
});

// `2 * {}` calls `valueOf`, which the host may change.
test("refuse arithmetic over an object operand", () => {
  const verdict = checkMove(`report(0); var spacing = {}; ${scaled}`, [1, 2], 1);
  assert.match(verdict.reason, /unit 2 is not a local allocating declaration/);
});

test("move a template and a concatenation of initialized const strings", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "derived-strings-"));
  const entry = path.join(tmp, "entry.mjs");
  const operation = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    [
      'report("before");',
      'const prefix = "item";',
      "const key = `[${prefix}]`;",
      'const label = key + ":" + prefix;',
      "export { label };",
    ].join("\n")
  );
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "labels.mjs", units: [1, 2, 3] }]));
  assert.equal(run([entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: '["before"]\n', exports: { label: "[item]:item" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

for (const [name, source, units] of [
  ["a late const", 'report(0); const key = `[${prefix}]`; const prefix = "item"; export { key };', [1, 2]],
  ["a mutable binding", 'report(0); let prefix = "item"; const key = `[${prefix}]`; export { key };', [1, 2]],
  ["object coercion", "report(0); const prefix = {}; const key = `[${prefix}]`; export { key };", [1, 2]],
]) {
  test(`refuse a template over ${name}`, () => {
    assert.equal(checkMove(source, units, 1).status, "rejected");
  });
}

test("membership distinguishes an own undefined field from an absent field", () => {
  const promise = ["--host-promise", "object-prototype-own-absent:key"];
  for (const [fields, branch, args] of [
    ["key: undefined", '("key" in props) ? 7 : fail()', []],
    ["size: 24", '("key" in props) ? fail() : 7', promise],
    ["size: 24", '"key" in props', promise],
  ]) {
    const source = `report(0); var props = { ${fields} }; var chosen = ${branch}; export { chosen };`;
    assert.equal(checkMove(source, [1, 2], 0, args).status, "accepted");
  }
  for (const [record, intervening, args] of [
    ["{}", "", []],
    ["{ __proto__: { key: 1 } }", "", promise],
    ["{}", "publish(props);", promise],
    ["{ key: undefined }", "", promise],
  ]) {
    const source = `report(0); var props = ${record}; ${intervening}
      var chosen = "key" in props ? fail() : 7; export { chosen };`;
    assert.equal(checkMove(source, [1, intervening ? 3 : 2], 1, args).status, "rejected");
  }
});
