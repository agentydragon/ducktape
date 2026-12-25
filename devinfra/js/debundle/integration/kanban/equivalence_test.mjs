// Debundle proves that splitting the published Kanban bundle into its source files changes nothing.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

test("every application file gets its own module with no host promise", () => {
  const output = path.join(process.env.TEST_TMPDIR, "split");
  const report = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "report.json");
  execFileSync(process.env.KANBAN_SPLIT, [output, report], { stdio: "inherit" });
  const { files, elapsedMs, verdict } = JSON.parse(readFileSync(report, "utf8"));
  console.log({ files: files.length, elapsedMs, status: verdict.status, reason: verdict.reason });

  assert.equal(verdict.status, "accepted", verdict.reason);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.hostPromises ?? [], []);
  // The bundler kept each file together, so no file needs two modules.
  assert.equal(new Set(files.map(({ file }) => file)).size, files.length);
  for (const file of ["src/App.tsx", "src/main.tsx", "src/components/kanban-board.tsx"])
    assert(
      files.some((entry) => entry.file === file),
      `${file} has no module`
    );
  for (const { target } of files) assert(existsSync(path.join(output, target)), target);
});
