import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { dump } from "../../translation/parser.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "stable_member_read");
const host = path.join(import.meta.dirname, "fixtures", "computed_initializer", "host.mjs");

function run(args, expectedExit) {
  const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return JSON.parse(result.stdout);
}

test("move a read of a record literal's own data property ahead of a host call", () => {
  const out = path.join(process.env.TEST_TMPDIR, "stable-member-read");
  const verdict = run([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], 0);
  assert.equal(verdict.status, "accepted");
  const consumer = path.join(fixture, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, {
    output: '["sizes"]\n2 1 3 {"small":1,"large":2} {"thin":100,"bold":1000}\n',
    exports: {},
  });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
});

function checkMove(source, move) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reads-"));
  const ast = path.join(tmp, "input.json");
  const operation = path.join(tmp, "move.json");
  writeFileSync(ast, JSON.stringify(dump(source)));
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", ...move }]));
  return run([ast, operation], 1);
}

const refused = {
  // Moving the read ahead of the write would read 2 instead of 3.
  "a write between the record and the read":
    "report(0); var sizes = { small: 1, large: 2 }; sizes.large = 3; var chosen = sizes.large; export { chosen };",
  "a getter":
    "report(0); var sizes = { get large() { report(1); return 2; } }; var chosen = sizes.large; export { chosen };",
  // `large` would come from `Object.prototype`, which the host may change.
  "a missing key": "report(0); var sizes = { small: 1 }; var chosen = sizes.large; export { chosen };",
};

for (const [name, source] of Object.entries(refused)) {
  test(`refuse a member read after ${name}`, () => {
    const units = name.startsWith("a write") ? [1, 3] : [1, 2];
    const verdict = checkMove(source, { units });
    console.log(JSON.stringify(verdict));
  });
}
