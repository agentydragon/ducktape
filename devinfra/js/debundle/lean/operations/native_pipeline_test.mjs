import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { checkDependencySplit, dependencyCases } from "./dependency_cases.mjs";

for (const scenario of dependencyCases) {
  const { fixture, flags, mode } = scenario;
  test(`the default launcher splits ${fixture} without the Node helper in ${mode} mode`, () => {
    const tmp = path.join(process.env.TEST_TMPDIR, fixture);
    const input = path.join(tmp, "input");
    const output = path.join(tmp, "output");
    cpSync(path.join(import.meta.dirname, "fixtures", fixture), input, { recursive: true, dereference: true });

    const env = { ...process.env };
    delete env.DEBUNDLE_LEAN_JS_FRONTEND;
    delete env.DEBUNDLE_LEAN_STAND_IN_FRONTEND;
    delete env.DEBUNDLE_LEAN_OUTPUT_FRONTEND;
    delete env.DEBUNDLE_LEAN_OUTPUT_PRINTER;
    delete env.DEBUNDLE_LEAN_OUTPUT_AUDIT;
    const args = [...flags, path.join(input, "entry.mjs"), path.join(input, "operations.json")];
    const result = spawnSync(process.env.OPERATIONS, [...args, output], { encoding: "utf8", env });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    checkDependencySplit(scenario, input, output, JSON.parse(result.stdout));

    const rollback = path.join(tmp, "rollback");
    const refused = spawnSync(process.env.OPERATIONS, [...args, rollback], {
      encoding: "utf8",
      env: { ...env, DEBUNDLE_LEAN_OUTPUT_PRINTER: "node" },
    });
    assert.equal(refused.status, 1, refused.stdout + refused.stderr);
    assert.match(JSON.parse(refused.stdout).reason, /Node helper unavailable.*:operations_with_node/);
    assert.equal(existsSync(rollback), false);
  });
}
