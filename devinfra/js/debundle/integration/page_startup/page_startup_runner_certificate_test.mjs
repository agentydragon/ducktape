import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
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
    `const answer = 42;
if (typeof require !== "undefined" || typeof DO_NOT_EXPORT_CRC !== "undefined") throw "unexpected loader";
const receiver = [];
const args = { get length() { return receiver.push(answer) === 1 ? 2 : 0; },
  get 0() { return {}; }, get 1() { return { value: receiver[0] }; } };
if (Object.assign.apply(null, args).value !== answer) throw "apply did not dispatch";
try {
  Object.assign.apply(null, { get length() { throw 17; } });
  throw 0;
} catch (reason) {
  if (reason !== 17 || receiver.length !== 1) throw reason;
}
export { answer };`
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
chunk_imports: {main: [{module: answer}]}
host: {import_meta: {env: absent}}
`
  );
  writeFileSync(
    path.join(modules, "main", "answer.yaml"),
    `imports: []
members:
  - name: answer
    selector:
      binding: { name: answer, kind: variable_declarator }
`
  );
  writeFileSync(path.join(certificateFixture, "js-files.txt"), "main.js\n");
  const writeDeployment = (random) =>
    writeFileSync(deployment, JSON.stringify({ profile: "window", version: 1, startup: { random } }));
  writeDeployment([]);
  const certify = (out, promises) =>
    spawnSync(
      process.env.DEBUNDLE,
      [
        "--deployment",
        deployment,
        "--lower-all",
        ...promises.flatMap((id) => ["--host-promise", id]),
        "--spec-config",
        config,
        "--modules-root",
        modules,
        "--chunk",
        "main=main.js",
        entry,
        out,
      ],
      { encoding: "utf8" }
    );
  const pagePromises = [
    "ecmascript",
    "window-startup",
    "typeof-require-undefined",
    "typeof-undefined:DO_NOT_EXPORT_CRC",
    "typeof-undefined:Buffer",
  ];
  const original = spawnSync(process.env.PAGE_STARTUP_RUNNER, [entry], { encoding: "utf8" });
  assert.equal(original.status, 0, original.stderr || original.stdout);
  assert.equal(JSON.parse(original.stdout).end, "normal", original.stdout);
  const certifiedOutput = path.join(certificateFixture, "certified");
  const certified = certify(certifiedOutput, pagePromises);
  assert.equal(certified.status, 0, certified.stderr || certified.stdout);
  const verdict = JSON.parse(certified.stdout);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(verdict.certificateStartup.candidateReplayMatched, true);
  assert.ok(verdict.hostPromises.some(({ id }) => id === "typeof-undefined:Buffer"));
  assert.deepEqual(
    verdict.moves.map((move) => move.units),
    [[0]]
  );
  assert.equal((await import(pathToFileURL(path.join(certifiedOutput, "main.js")))).answer, 42);

  // The ECMAScript apply frame waits on a getter that enters EventTarget.
  // Its options getter enters Array.push before either outer call is done.
  writeFileSync(
    entry,
    `const answer = 42;
const markers = [];
const args = {
  get length() {
    const node = document.createTextNode("ready");
    window.addEventListener("change", () => {}, {
      get capture() { return markers.push(node.data) === 0; },
    });
    return markers[0] === "ready" ? 2 : 0;
  },
  get 0() { return {}; },
  get 1() { return { value: answer }; },
};
if (Object.assign.apply(null, args).value !== answer || markers.length !== 1) throw "lost host frame";
export { answer };`
  );
  const crossed = certify(path.join(certificateFixture, "crossed-layers"), pagePromises);
  assert.equal(crossed.status, 0, crossed.stderr || crossed.stdout);
  assert.deepEqual(JSON.parse(crossed.stdout).certificateStartup.registrations, [{ target: "window", type: "change" }]);

  writeFileSync(
    entry,
    `const answer = 42;
if (typeof require !== "undefined") throw "unexpected loader";
export { answer };`
  );
  const rejectedOutput = path.join(certificateFixture, "incorrect-promises");
  const rejected = certify(
    rejectedOutput,
    pagePromises.filter((id) => id !== "typeof-require-undefined")
  );
  assert.equal(rejected.status, 1, rejected.stderr || rejected.stdout);
  assert.match(JSON.parse(rejected.stdout).reason, /reference startup stopped.*typeof require/);
  assert.equal(existsSync(rejectedOutput), false);

  writeFileSync(
    entry,
    `const answer = 42;
const text = document.createTextNode("");
new window.MutationObserver(() => {}).observe(text, { characterData: true });
text.data = 1;
if (text.data !== "1") throw "text mutation did not finish synchronously";
export { answer };`
  );
  const observed = spawnSync(process.env.PAGE_STARTUP_RUNNER, [entry], { encoding: "utf8" });
  assert.equal(observed.status, 0, observed.stderr || observed.stdout);
  assert.equal(JSON.parse(observed.stdout).end, "normal");
  const observerOutput = path.join(certificateFixture, "observer-delivery");
  const observer = certify(observerOutput, pagePromises);
  assert.equal(observer.status, 1, observer.stderr || observer.stdout);
  assert.match(JSON.parse(observer.stdout).reason, /MutationObserver delivery outside startup certification/);
  assert.equal(existsSync(observerOutput), false);

  // The move still checks. Startup now requests a draw the modeled page
  // cannot supply. An equal prefix cannot authorize publication.
  writeFileSync(entry, "const answer = 42; Math.random(); export { answer };");
  const stoppedOutput = path.join(certificateFixture, "stopped");
  const stopped = certify(stoppedOutput, pagePromises);
  assert.equal(stopped.status, 1, stopped.stderr || stopped.stdout);
  const refusal = JSON.parse(stopped.stdout);
  assert.equal(refusal.status, "rejected");
  assert.match(refusal.reason, /Math.random exhausted the deployment input/);
  assert.equal(existsSync(stoppedOutput), false);

  writeDeployment(["3fe0000000000000"]);
  const replayedOutput = path.join(certificateFixture, "replayed");
  const replayed = certify(replayedOutput, pagePromises);
  assert.equal(replayed.status, 0, replayed.stderr || replayed.stdout);
  const replayedVerdict = JSON.parse(replayed.stdout);
  assert.equal(replayedVerdict.guarantee, "all-outcomes");
  assert.equal(replayedVerdict.reference.end, "normal");
  assert.equal(replayedVerdict.certificateStartup.end, "normal");
  assert.equal(replayedVerdict.certificateStartup.randomConsumed, 1);
  assert.equal((await import(pathToFileURL(path.join(replayedOutput, "main.js")))).answer, 42);

  writeFileSync(entry, "const answer = 42; export { answer };");
  const unusedOutput = path.join(certificateFixture, "unused-observation");
  const unused = certify(unusedOutput, pagePromises);
  assert.equal(unused.status, 1, unused.stderr || unused.stdout);
  assert.match(JSON.parse(unused.stdout).reason, /unused Math.random deployment inputs/);
  assert.equal(existsSync(unusedOutput), false);
}
