import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

test("Operations emits a working split with its defaults and the Node helper unavailable", () => {
  const tmp = process.env.TEST_TMPDIR;
  const input = path.join(tmp, "input");
  const output = path.join(tmp, "output");
  cpSync(path.join(import.meta.dirname, "fixtures/stand_in"), input, { recursive: true, dereference: true });

  // This fixture has a BigInt provider that the checker can only handle as an opaque stand-in.
  const env = {
    ...process.env,
    SPLIT_PROOF_MODULE_IO: path.join(tmp, "unavailable-module-io"),
  };
  delete env.SPLIT_PROOF_JS_FRONTEND;
  delete env.SPLIT_PROOF_STAND_IN_FRONTEND;
  delete env.SPLIT_PROOF_OUTPUT_FRONTEND;
  delete env.SPLIT_PROOF_OUTPUT_PRINTER;
  delete env.SPLIT_PROOF_OUTPUT_AUDIT;
  const args = [path.join(input, "entry.mjs"), path.join(input, "operations.json")];
  const stdout = execFileSync(process.env.OPERATIONS_CORE, [...args, output], { encoding: "utf8", env });
  const verdict = JSON.parse(stdout);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["dependency.mjs", "entry.mjs", "scale.mjs"]);
  assert.deepEqual(readFileSync(path.join(output, "dependency.mjs")), readFileSync(path.join(input, "dependency.mjs")));
  const execute = (tree) => execFileSync(process.execPath, [path.join(tree, "entry.mjs")], { encoding: "utf8" });
  const expected = execute(input);
  assert.equal(expected, "total 18\n");
  assert.equal(execute(output), expected);

  const rollback = path.join(tmp, "rollback");
  const refused = spawnSync(process.env.OPERATIONS_CORE, [...args, rollback], {
    encoding: "utf8",
    env: { ...env, SPLIT_PROOF_OUTPUT_PRINTER: "node" },
  });
  assert.equal(refused.status, 1, refused.stdout + refused.stderr);
  assert.match(JSON.parse(refused.stdout).reason, /unavailable-module-io/);
  assert.equal(existsSync(rollback), false);
});
