import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { writeDeployment } from "../translation/testing/deployment_manifest.mjs";
import { expectationLedger, observeExpectations } from "./expectations.mjs";

const partial = { stdout: "", source: { "main/entry.js": { contains: ["value"] } }, check_all_js: true, future: true };
for (const status of ["unchecked", "refused"]) {
  const items = expectationLedger(partial, status);
  for (const name of ["source:main/entry.js", "check_all_js", "unrepresented:future"])
    assert.equal(items.find((item) => item.assertion === name).status, status);
  assert.equal(items.find((item) => item.assertion === "exports").status, "inapplicable");
}

const root = process.env.TEST_TMPDIR;
const out = path.join(root, "report.jsonl");
const keep = path.join(root, "kept");
const runner = fileURLToPath(new URL("./run_cases.mjs", import.meta.url));
const run = (cmd, args, opts) => {
  const r = spawnSync(cmd, args, { encoding: "utf8", ...opts });
  return { code: r.status, stdout: r.stdout ?? "", stderr: r.stderr ?? "", failure: r.error?.message ?? null };
};
const nodeRun = (_, file, cwd) => run(process.execPath, [file], { cwd });

const missingId = "emission/catchall_exports/unclaimed";
const missing = run(process.execPath, [runner, "--certify", "--filter", missingId, "--out", out]);
assert.equal(missing.code, 0, missing.stdout + missing.stderr);
const missingRow = JSON.parse(readFileSync(out, "utf8").trim());
assert.equal(missingRow.id, missingId);
assert.equal(missingRow.outcome, "missing-certificate");
assert.equal(missingRow.behavior, "unchecked");
assert(missingRow.expectations.every(({ status }) => ["unchecked", "inapplicable"].includes(status)));

const id = "ordered_plan/spec";
const baseline = path.join(root, "baseline.jsonl");
writeFileSync(baseline, JSON.stringify({ id, outcome: "agree-accept" }) + "\n");
const certified = run(process.execPath, [
  runner,
  "--certify",
  "--cases",
  fileURLToPath(new URL("./fixtures/", import.meta.url)),
  "--baseline",
  baseline,
  "--out",
  out,
  "--keep",
  keep,
]);
assert.equal(certified.code, 0, certified.stdout + certified.stderr);
const row = JSON.parse(readFileSync(out, "utf8").trim());
assert.equal(row.id, id);
assert.equal(row.outcome, "certified");
assert.deepEqual(row.emission, { guarantee: "all-outcomes", scope: "ordered-plan" });
assert.deepEqual(row.disk, row.emission);
assert.equal(row.behavior, "pass");
assert(row.expectations.every(({ status }) => ["pass", "inapplicable"].includes(status)));
assert.equal(row.expectations.find(({ assertion }) => assertion === "probes:read.probe.mjs").status, "pass");
const entryNamespace = row.expectations.find(({ assertion }) => assertion === "exports:static/app/entry.js");
assert.deepEqual(entryNamespace.detail, { original: ["result"], emitted: ["result"] });

const authoredOwner = "static/app/modules/x.js";
const authoredResidual = "static/app/modules/residual.js";
const assertion = (ledger, name) => ledger.find((item) => item.assertion === name);
assert.deepEqual(assertion(row.expectations, `exports:${authoredOwner}`), {
  assertion: `exports:${authoredOwner}`,
  status: "pass",
  detail: { original: ["result"], emitted: ["c"], file: "x.mjs" },
});
assert.deepEqual(assertion(row.expectations, `exports:${authoredResidual}`), {
  assertion: `exports:${authoredResidual}`,
  status: "pass",
  detail: { original: ["result"], emitted: ["a", "z"], file: "residual.mjs" },
});
assert.deepEqual(assertion(row.expectations, "check_all_js"), {
  assertion: "check_all_js",
  status: "pass",
  detail: { files: ["entry.mjs", "residual.mjs", "x.mjs"], failures: [] },
});
const stage = path.join(keep, id);
const output = path.join(stage, "certified");
const residual = path.join(output, "residual.mjs");
const originalResidual = readFileSync(residual, "utf8");
const source = path.join(stage, "static/app.js");
const certificate = path.join(stage, "spec.certificate.json");
const spec = path.join(stage, "certificate-spec.json");

const wrongSpec = path.join(stage, "wrong-owner.json");
const wrongPlacementSpec = JSON.parse(readFileSync(spec, "utf8"));
wrongPlacementSpec.modules["x.mjs"] = [];
wrongPlacementSpec.modules["entry.mjs"].unshift("#2");
writeFileSync(wrongSpec, JSON.stringify(wrongPlacementSpec));
const wrongOutput = path.join(stage, "wrong-owner");
const wrongManifest = writeDeployment(source, wrongSpec, wrongOutput);
const wrongPlacement = run(process.env.LOWERSPLIT, [wrongManifest, wrongOutput, "--certificate", certificate]);
assert.equal(wrongPlacement.code, 1, wrongPlacement.stdout + wrongPlacement.stderr);
assert.equal(JSON.parse(wrongPlacement.stdout).reason_code, "certificate_rejected");
assert(!existsSync(wrongOutput));

const observe = () =>
  observeExpectations({
    accept: {
      stdout: "",
      exports: {
        [authoredOwner]: { include: ["c"] },
        [authoredResidual]: { exclude: ["c"] },
      },
      check_all_js: true,
    },
    stage: stage,
    chunkFile: "static/app.js",
    output: output,
    entry: row.entry,
    moduleOutputs: new Map([
      [authoredOwner, "x.mjs"],
      [authoredResidual, "residual.mjs"],
    ]),
    run,
    nodeRun,
  });

// Add a second cell with the same numeric value under the wrong namespace.
// The entry's normal output and all JS syntax still pass.
writeFileSync(residual, originalResidual + "\nconst wrongC = 3; export { wrongC as c };\n");
const wrongOwner = observe();
assert.equal(assertion(wrongOwner, "stdout:emitted").status, "pass");
assert.equal(assertion(wrongOwner, `exports:${authoredOwner}`).status, "pass");
assert.equal(assertion(wrongOwner, `exports:${authoredResidual}`).status, "fail");
assert.equal(assertion(wrongOwner, "check_all_js").status, "pass");
const manifest = writeDeployment(source, spec, output);
const diskCheck = () => run(process.env.LOWERSPLIT, [manifest, output, "--certificate", certificate, "--check-output"]);
const wrongNamespace = diskCheck();
assert.equal(wrongNamespace.code, 1, wrongNamespace.stdout + wrongNamespace.stderr);
assert.equal(JSON.parse(wrongNamespace.stdout).reason_code, "certificate_rejected");

writeFileSync(residual, originalResidual);
const ownerFile = path.join(output, "x.mjs");
const ownerSource = readFileSync(ownerFile, "utf8");
const sourceLedger = () =>
  observeExpectations({
    accept: {
      stdout: "",
      source: {
        [authoredOwner]: { contains: ["export"], excludes: ["forbidden"], occurrences_at_least: { export: 1 } },
        "static/app/modules/unmapped.js": { contains: ["export"] },
      },
    },
    stage: stage,
    chunkFile: "static/app.js",
    output: output,
    entry: row.entry,
    moduleOutputs: new Map([[authoredOwner, "x.mjs"]]),
    run,
    nodeRun,
  });
const initialSource = sourceLedger();
assert.deepEqual(assertion(initialSource, `source:${authoredOwner}`), {
  assertion: `source:${authoredOwner}`,
  status: "pass",
  detail: { file: "x.mjs", missing: [], unexpected: [], tooFew: [] },
});
assert.equal(assertion(initialSource, "source:static/app/modules/unmapped.js").status, "unchecked");
writeFileSync(ownerFile, ownerSource + "\n// forbidden\n");
const wrongSource = sourceLedger();
assert.equal(assertion(wrongSource, "stdout:emitted").status, "pass");
assert.deepEqual(assertion(wrongSource, `source:${authoredOwner}`), {
  assertion: `source:${authoredOwner}`,
  status: "fail",
  detail: { file: "x.mjs", missing: [], unexpected: ["forbidden"], tooFew: [] },
});
writeFileSync(ownerFile, ownerSource);
const probeOwner = () =>
  run(process.execPath, [
    "--input-type=module",
    "-e",
    "const m = await import(process.argv[1]); console.log(JSON.stringify([Object.keys(m), m.c]));",
    pathToFileURL(ownerFile).href,
  ]);
assert.equal(probeOwner().stdout, '[["c"],3]\n');
// Preserve both the owner's export name and its observed primitive value while
// changing the exported cell. The runtime ledger still passes; disk readback catches it.
const wrongCell = ownerSource.replace(/export\s*\{\s*c\s*\}/, "const wrongC = 3; export { wrongC as c }");
assert.notEqual(wrongCell, ownerSource);
writeFileSync(ownerFile, wrongCell);
assert.equal(probeOwner().stdout, '[["c"],3]\n');
assert(observe().every(({ status }) => ["pass", "inapplicable"].includes(status)));
const wrongBinding = diskCheck();
assert.equal(wrongBinding.code, 1, wrongBinding.stdout + wrongBinding.stderr);
assert.equal(JSON.parse(wrongBinding.stdout).status, "rejected");
writeFileSync(ownerFile, ownerSource);
const unused = path.join(output, "unused.mjs");
writeFileSync(unused, "const = ;");
const badSyntax = observe();
assert.equal(assertion(badSyntax, "stdout:emitted").status, "pass");
assert.equal(assertion(badSyntax, "check_all_js").status, "fail");
assert.deepEqual(assertion(badSyntax, "check_all_js").detail.failures, ["unused.mjs"]);
