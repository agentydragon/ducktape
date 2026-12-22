import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, copyFileSync, mkdirSync, mkdtempSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
function verdictFor(args, status) {
  const cmd = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(cmd.error);
  assert.equal(cmd.status, status, cmd.stdout + cmd.stderr);
  assert.equal(existsSync(args.at(-1)), status === 0);
  const verdict = JSON.parse(cmd.stdout);
  assert.equal(verdict.mode, "certified-startup");
  return verdict;
}

function setup(config, owners) {
  const dir = import.meta.dirname;
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "calls-"));
  const modules = path.join(root, "modules");
  const out = path.join(root, "out");
  mkdirSync(modules);
  for (const owner of owners) {
    const file = owner + ".yaml";
    copyFileSync(path.join(dir, "modules", file), path.join(modules, file));
  }
  const entry = path.join(dir, "entry.mjs");
  const args = [
    "--renames=off",
    "--spec-config",
    path.join(dir, config + ".yaml"),
    "--modules-root",
    modules,
    "--chunk",
    "main=entry.mjs",
    entry,
    out,
  ];
  return { args, entry, out };
}

async function client(file) {
  const { anchor, first, second, state, visit } = await import(pathToFileURL(file));
  assert.deepEqual([anchor, first, second, state.order, state.value], [17, 1, 1, 12, 1]);
  const seen = [];
  assert.throws(
    () =>
      visit((outer) =>
        visit((inner) => {
          seen.push(outer, inner);
          throw new RangeError();
        })
      ),
    RangeError
  );
  assert.deepEqual(seen, [2, 3]);
  assert.equal(state.value, 12);
  assert.equal(
    visit((value) => value),
    13
  );
  assert.equal(state.value, 26);
}

test("three owners preserve startup order and nested calls after a throw", async () => {
  const { args, entry, out } = setup("ordered", ["base", "leading", "last"]);
  await client(entry);
  const verdict = verdictFor(args, 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(new Set(verdict.moves.map(({ owner }) => owner)), new Set(["base", "leading", "last"]));
  await client(path.join(out, "entry.mjs"));
});

test("sealing before the first write cannot be certified as normal startup", () => {
  const { args } = setup("inverted", ["base", "anchored", "first"]);
  const verdict = verdictFor(args, 1);
  assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
});
