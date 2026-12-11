import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

test("Operations emits a working split from the default launcher without the Node helper", () => {
  const tmp = process.env.TEST_TMPDIR;
  const input = path.join(tmp, "input");
  const output = path.join(tmp, "output");
  cpSync(path.join(import.meta.dirname, "fixtures/stand_in"), input, { recursive: true, dereference: true });

  // This fixture has a BigInt provider that the checker can only handle as an opaque stand-in.
  const env = { ...process.env };
  delete env.DEBUNDLE_LEAN_JS_FRONTEND;
  delete env.DEBUNDLE_LEAN_STAND_IN_FRONTEND;
  delete env.DEBUNDLE_LEAN_OUTPUT_FRONTEND;
  delete env.DEBUNDLE_LEAN_OUTPUT_PRINTER;
  delete env.DEBUNDLE_LEAN_OUTPUT_AUDIT;
  const args = ["--placement-only", path.join(input, "entry.mjs"), path.join(input, "operations.json")];
  const stdout = execFileSync(process.env.OPERATIONS, [...args, output], { encoding: "utf8", env });
  const verdict = JSON.parse(stdout);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["dependency.mjs", "entry.mjs", "scale.mjs"]);
  assert.deepEqual(readFileSync(path.join(output, "dependency.mjs")), readFileSync(path.join(input, "dependency.mjs")));
  const execute = (tree) => execFileSync(process.execPath, [path.join(tree, "entry.mjs")], { encoding: "utf8" });
  const expected = execute(input);
  assert.equal(expected, "total 18\n");
  assert.equal(execute(output), expected);

  const rollback = path.join(tmp, "rollback");
  const refused = spawnSync(process.env.OPERATIONS, [...args, rollback], {
    encoding: "utf8",
    env: { ...env, DEBUNDLE_LEAN_OUTPUT_PRINTER: "node" },
  });
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /Node helper unavailable.*:operations_with_node/);
  assert.equal(existsSync(rollback), false);
});
