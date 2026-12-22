// Faults after a real successful check must still fail the run.
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { mock } from "node:test";
import { frontBundle, frontTree, UnsupportedSyntax } from "./frontend.mjs";
import { checkerVerdict } from "./checker_verdict.mjs";
import { fuzz, run } from "./fuzz.mjs";

const out = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? tmpdir(), "faults_"));
const options = (count) => [
  "--ast-corpus",
  "--seed",
  "17",
  "--count",
  String(count),
  "--trees",
  "1",
  "--jobs",
  "1",
  "--require-accepted",
  "--out",
  out,
];
const control = await fuzz(options(1));
assert.equal(control.checkedTrees, 1);
const invalid = path.join(out, "invalid.mjs");
writeFileSync(invalid, "const x;\n");
assert.throws(() => frontBundle(invalid), UnsupportedSyntax);
const mixed = await fuzz(options(2), {
  bundleFrontend: (file) => frontBundle(file.endsWith("b1/bundle.mjs") ? invalid : file),
});
assert.deepEqual(mixed, { ...control, refused: 1 });
await assert.rejects(fuzz(options(1), { treeFrontend: () => frontBundle(invalid) }), /no trees checked/);

async function fault(hooks, expected, retained) {
  await assert.rejects(fuzz(options(2), hooks), (error) => {
    assert.match(error.message, /seed 17, bundle 1/);
    assert.equal(error.cause, expected);
    return true;
  });
  const dir = path.join(out, "failure_17_1");
  assert(existsSync(path.join(dir, retained)));
  rmSync(dir, { recursive: true });
}
const bug = new TypeError("bad binding");
await fault(
  {
    treeFrontend(dir, entry) {
      if (dir.includes("/b1/")) throw bug;
      return frontTree(dir, entry);
    },
  },
  bug,
  "t0/out/entry.js"
);
const io = Object.assign(new Error("write failed"), { code: "EIO" });
await fault(
  {
    write(file, data) {
      if (file.endsWith("b1/bundle.json")) throw io;
      writeFileSync(file, data);
    },
  },
  io,
  "bundle.mjs"
);

await assert.rejects(fuzz(options(1), { checker: path.join(out, "absent") }), /ENOENT/);
for (const status of [0, 1, 4, 139]) {
  assert.throws(() => checkerVerdict({ status, stdout: "panic", stderr: "" }), /unexpected translate exit/);
}
// A rejection line alone cannot turn a contradictory or failed checker run into a killed mutant.
const refusal = { status: 1, stdout: "TRANSLATION REJECT: changed literal\n", stderr: "" };
assert.equal(checkerVerdict(refusal), "reject");
for (const failed of [
  { ...refusal, stderr: "internal error: read failed\n" },
  { ...refusal, stdout: refusal.stdout + "PLAN SOUND\n" },
]) {
  assert.throws(() => checkerVerdict(failed), /unexpected translate exit/);
}
const crash = path.join(out, "crash.mjs");
writeFileSync(crash, 'process.kill(process.pid, "SIGTERM");\n');
await assert.rejects(run(process.execPath, [crash]), /terminated by SIGTERM/);

// Advance only the parent's clock. No scheduling race or shortened production timeout.
mock.timers.enable({ apis: ["setTimeout"] });
try {
  const pending = run(process.execPath, [crash]);
  mock.timers.runAll();
  await assert.rejects(pending, /timed out/);
} finally {
  mock.timers.reset();
}
