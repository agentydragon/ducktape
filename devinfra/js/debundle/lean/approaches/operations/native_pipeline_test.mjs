import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { cpSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

test("Operations emits a working split with the Node helper unavailable", () => {
  const tmp = process.env.TEST_TMPDIR;
  const input = path.join(tmp, "input");
  const output = path.join(tmp, "output");
  cpSync(path.join(import.meta.dirname, "fixtures/stand_in"), input, { recursive: true, dereference: true });

  // This fixture has a BigInt provider that the checker can only handle as an opaque stand-in.
  const stdout = execFileSync(
    process.env.OPERATIONS_CORE,
    [path.join(input, "entry.mjs"), path.join(input, "operations.json"), output],
    {
      encoding: "utf8",
      env: {
        ...process.env,
        SPLIT_PROOF_MODULE_IO: path.join(tmp, "unavailable-module-io"),
        SPLIT_PROOF_JS_FRONTEND: "native",
        SPLIT_PROOF_STAND_IN_FRONTEND: "native",
        SPLIT_PROOF_OUTPUT_PRINTER: "native",
        SPLIT_PROOF_OUTPUT_FRONTEND: "native",
        SPLIT_PROOF_OUTPUT_AUDIT: "0",
      },
    }
  );
  const verdict = JSON.parse(stdout);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["dependency.mjs", "entry.mjs", "scale.mjs"]);
  assert.deepEqual(readFileSync(path.join(output, "dependency.mjs")), readFileSync(path.join(input, "dependency.mjs")));
  const execute = (tree) => execFileSync(process.execPath, [path.join(tree, "entry.mjs")], { encoding: "utf8" });
  const expected = execute(input);
  assert.equal(expected, "total 18\n");
  assert.equal(execute(output), expected);
});
