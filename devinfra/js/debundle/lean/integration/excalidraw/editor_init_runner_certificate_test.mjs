import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

{
  const certificateFixture = path.join(process.env.TEST_TMPDIR, "authored-certificate");
  const modules = path.join(certificateFixture, "modules");
  mkdirSync(path.join(modules, "main"), { recursive: true });
  const entry = path.join(certificateFixture, "main.js");
  const config = path.join(certificateFixture, "config.yaml");
  const deployment = path.join(certificateFixture, "deployment.json");
  writeFileSync(
    entry,
    "const answer = 42; const first = (parts) => parts[0]; const label = first`ready`; export { answer, label };"
  );
  writeFileSync(
    config,
    `main_chunk_id: main
module_roots:
  main: main
inputs:
  root: .
  js_list_path: js-files.txt
unassigned_mode:
  main: { kind: inline_in_entry }
import_order:
  main: [answer]
`
  );
  writeFileSync(
    path.join(modules, "main", "answer.yaml"),
    `members:
  - name: answer
    selector:
      binding: { name: answer, kind: variable_declarator }
`
  );
  writeFileSync(path.join(certificateFixture, "js-files.txt"), "main.js\n");
  writeFileSync(deployment, JSON.stringify({ random: [], platform: "Linux", userAgent: "Node fixture" }));
  const pagePromises = ["standard-globals", "import-meta-absent-env"];
  const hostFlags = (promises) => ["--lower-all", ...promises.flatMap((id) => ["--host-promise", id])];
  const authored = ["--spec-config", config, "--modules-root", modules];
  const placementArgs = (out, mode) => [...mode, "--chunk", "main=main.js", entry, out];
  const origin = "http://127.0.0.1";
  const certify = (args, promises = pagePromises, flags = []) =>
    spawnSync(
      process.env.EDITOR_INIT_RUNNER,
      ["--check-authored", origin, deployment, ...hostFlags(promises), ...flags, ...args],
      { encoding: "utf8" }
    );
  const certifiedOutput = path.join(certificateFixture, "certified");
  const certified = certify(placementArgs(certifiedOutput, authored));
  assert.equal(certified.status, 0, certified.stderr || certified.stdout);
  const verdict = JSON.parse(certified.stdout);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(
    verdict.moves.map((move) => move.units),
    [[0]]
  );
  const output = await import(pathToFileURL(path.join(certifiedOutput, "main.js")));
  assert.equal(output.answer, 42);
  assert.equal(output.label, "ready");

  const rejectedOutput = path.join(certificateFixture, "incorrect-promises");
  const rejected = certify(placementArgs(rejectedOutput, authored), ["import-meta-absent-env"]);
  assert.equal(rejected.status, 1, rejected.stderr || rejected.stdout);
  assert.match(JSON.parse(rejected.stdout).reason, /requires the exact page host promises/);
  assert.equal(existsSync(rejectedOutput), false);

  // Show the same placement publishes through the ordinary CLI before
  // requiring this deployment to answer the retained Math.random call.
  const stoppedSource = "const answer = 42; Math.random(); export { answer };";
  writeFileSync(entry, stoppedSource);
  const ordinaryOutput = path.join(certificateFixture, "ordinary");
  const ordinary = spawnSync(
    process.env.OPERATIONS,
    [...hostFlags(pagePromises), ...placementArgs(ordinaryOutput, authored)],
    { encoding: "utf8" }
  );
  assert.equal(ordinary.status, 0, ordinary.stderr || ordinary.stdout);
  const ordinaryVerdict = JSON.parse(ordinary.stdout);
  assert.deepEqual(ordinaryVerdict.moves, verdict.moves);
  assert.equal(ordinaryVerdict.certificateStartup, undefined);
  assert.equal(existsSync(path.join(ordinaryOutput, "main.js")), true);

  const placement = path.join(certificateFixture, "placement.json");
  writeFileSync(
    placement,
    JSON.stringify({
      chunk_id: "main",
      source_sha256: createHash("sha256").update(stoppedSource).digest("hex"),
      import_order: ["answer"],
      units: [
        { ordinal: 0, owner: "answer", members: { answer: "answer" } },
        { ordinal: 1, owner: null },
        { ordinal: 2, owner: null },
      ],
    })
  );
  for (const [name, mode, flags] of [
    ["authored-batch", authored, []],
    ["resolved-sequential", ["--placements", placement, "--sequential"], ["--keep-going", "--renames=off"]],
  ]) {
    const stoppedOutput = path.join(certificateFixture, name);
    const stopped = certify(placementArgs(stoppedOutput, mode), pagePromises, flags);
    assert.equal(stopped.status, 1, stopped.stderr || stopped.stdout);
    const refusal = JSON.parse(stopped.stdout);
    assert.equal(refusal.status, "rejected");
    assert.match(refusal.reason, /Math.random exhausted the deployment input/);
    assert.deepEqual(refusal.moves, ordinaryVerdict.moves);
    assert.equal(refusal.certificateStartup, undefined);
    assert.equal(existsSync(stoppedOutput), false);
  }

  const log = path.join(certificateFixture, "operations.json");
  writeFileSync(log, JSON.stringify([{ source: "main.js", target: "answer.mjs", units: [0] }]));
  const logOutput = path.join(certificateFixture, "positional");
  const positional = certify([entry, log, logOutput]);
  assert.equal(positional.status, 1, positional.stderr || positional.stdout);
  assert.equal(JSON.parse(positional.stdout).status, "rejected");
  assert.equal(existsSync(logOutput), false);
}
