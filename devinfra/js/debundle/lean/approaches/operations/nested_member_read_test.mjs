import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { dump } from "../../translation/parser.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "nested_member_read");
const host = path.join(import.meta.dirname, "fixtures", "computed_initializer", "host.mjs");

function run(args, expectedExit) {
  const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return JSON.parse(result.stdout);
}

test("move object and array literals reading record properties ahead of a host call", () => {
  const out = path.join(process.env.TEST_TMPDIR, "nested-member-read");
  const verdict = run([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], 0);
  assert.equal(verdict.status, "accepted");
  const consumer = path.join(fixture, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, {
    output: '["props"]\n{"fontFamily":5,"roughness":1,"size":20} [1,5] 1 {"virgil":1,"excalifont":5}\n',
    exports: {},
  });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
});

function checkMove(source, units, expectedExit) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "nested-"));
  const ast = path.join(tmp, "input.json");
  const operation = path.join(tmp, "move.json");
  writeFileSync(ast, JSON.stringify(dump(source)));
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  return run([ast, operation], expectedExit);
}

const record = "var sizes = { small: 1, large: 2 };";

// Each case moves the record and the literal reading it past `report`.
for (const [name, [declaration, literal]] of Object.entries({
  "an object": [record, "{ pick: sizes.large, label: 'large' }"],
  "an array": [record, "[sizes.small, sizes.large]"],
  // String, boolean and null facts read beside boolean, null and undefined leaves.
  "a primitive-field": [
    "var sizes = { name: 'dark', strict: true, parent: null };",
    "{ name: sizes.name, strict: sizes.strict, parent: sizes.parent, off: false, none: null, gone: undefined }",
  ],
})) {
  test(`move ${name} literal reading a record past a host call`, () => {
    const source = `report(0); ${declaration} var chosen = ${literal}; export { chosen };`;
    assert.equal(checkMove(source, [1, 2], 0).status, "accepted");
  });
}

// Moving the literal ahead of the write would read 2 instead of 3.
test("refuse a nested read after a write to the record", () => {
  const source = `report(0); ${record} sizes.large = 3; var chosen = { pick: sizes.large }; export { chosen };`;
  assert.match(checkMove(source, [1, 3], 1).reason, /unit 3 is not a local allocating declaration/);
});

// `sizes.large.value` reads a property of a Number, whose prototype the host may change.
test("refuse a nested read of a read", () => {
  const source = `report(0); ${record} var chosen = { pick: sizes.large.value }; export { chosen };`;
  assert.match(checkMove(source, [1, 2], 1).reason, /unit 2 may throw ahead/);
});
