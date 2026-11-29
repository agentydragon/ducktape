import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  existsSync,
  lstatSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  readlinkSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { writeDeployment } from "./deployment_manifest.mjs";

function outputStat(file) {
  try {
    return lstatSync(file, { throwIfNoEntry: false });
  } catch (error) {
    if (error.code === "ENOTDIR") return undefined;
    throw error;
  }
}

function inspectOutput(directory, stat, capture) {
  const files = [];
  const snapshot = [];
  function visit(file, relative, info) {
    if (info.isFile() && relative) files.push(relative);
    if (capture) {
      let bytes;
      if (info.isFile()) bytes = readFileSync(file);
      if (info.isSymbolicLink()) bytes = readlinkSync(file, { encoding: "buffer" });
      snapshot.push([relative, info.mode, info.mtimeMs, info.ctimeMs, bytes]);
    }
    if (info.isDirectory()) {
      for (const name of readdirSync(file).sort()) {
        const child = path.join(file, name);
        visit(child, path.join(relative, name), lstatSync(child));
      }
    }
  }
  if (stat) visit(directory, "", stat);
  return { files: files.sort(), snapshot };
}

function invoke(args, timeoutMs) {
  const result = spawnSync(process.env.LOWERSPLIT, args, {
    encoding: "utf8",
    maxBuffer: 64 * 1024 * 1024,
    ...(timeoutMs ? { timeout: timeoutMs } : {}),
  });
  if (result.error) throw result.error;
  return result;
}

/** Verify a fixed rule, or search for a certificate before verifying an exploratory fixture. */
export function split({
  source,
  ast,
  manifest,
  spec,
  out,
  rule,
  checkedArtifact = false,
  hostContract,
  require: guarantee,
  structural = false,
  checkOutput = false,
  allowExistingOut = false,
  deploymentOrigin,
  deploymentPreset,
  deploymentImportMap,
  timeoutMs,
}) {
  const inputCount = Number(source !== undefined) + Number(ast !== undefined);
  assert.equal(inputCount + Number(manifest !== undefined), 1, "provide source, ast, or a deployment manifest");
  assert(manifest || spec, "spec is required when source or ast is provided");
  assert(out, "out is required");
  assert(process.env.LOWERSPLIT, "LOWERSPLIT is required");
  const originalOutput = outputStat(out);
  const existed = originalOutput !== undefined;
  assert(
    checkOutput ? existed : !existed || allowExistingOut,
    checkOutput ? "checkOutput requires an existing output directory" : "out must not exist"
  );
  const before =
    existed && (allowExistingOut || checkOutput) ? inspectOutput(out, originalOutput, true).snapshot : null;

  const input = source ?? ast;
  const deployment = manifest ?? writeDeployment(input, spec, out);
  const args = [];
  if (guarantee) args.push("--require", guarantee);
  if (hostContract) args.push("--host-contract", hostContract);
  if (structural) args.push("--structural");
  if (deploymentOrigin) args.push("--deployment-origin", deploymentOrigin);
  if (deploymentPreset) args.push("--deployment-preset", deploymentPreset);
  if (deploymentImportMap) args.push("--deployment-import-map", deploymentImportMap);
  const outputArgs = (...flags) => [deployment, out, ...flags, ...args, ...(checkOutput ? ["--check-output"] : [])];
  let result;
  if (checkedArtifact) {
    // These fixtures call the test-only artifact checker directly.
    assert(!rule, "the test-only artifact checker does not take a rule");
    result = invoke(outputArgs(), timeoutMs);
  } else {
    const scratch = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? tmpdir(), "split-certificate-"));
    try {
      const certificate = path.join(scratch, "certificate.json");
      if (rule) {
        writeFileSync(certificate, JSON.stringify({ rule }));
      } else {
        result = invoke(["--find-certificate", deployment, certificate, ...args], timeoutMs);
        assert.equal(existsSync(certificate), result.status === 0, result.stdout + result.stderr);
        if (result.status === 0) {
          const found = JSON.parse(result.stdout);
          assert.deepEqual(found, { status: "found", ...JSON.parse(readFileSync(certificate)) });
        }
      }
      if (rule || result.status === 0) result = invoke(outputArgs("--certificate", certificate), timeoutMs);
    } finally {
      rmSync(scratch, { recursive: true });
    }
  }
  const log = result.stdout + result.stderr;
  assert([0, 1].includes(result.status), log);
  const lines = result.stdout.trim().split(/\r?\n/);
  assert.equal(lines.length, 1, `expected one JSON verdict line: ${log}`);
  let verdict;
  try {
    verdict = JSON.parse(lines.at(-1));
  } catch (error) {
    throw new Error(`lowersplit returned no JSON verdict: ${log}`, { cause: error });
  }
  assert(["certified", "rejected"].includes(verdict.status), log);
  assert.equal(verdict.requested, guarantee ?? "normal-completion", log);
  assert.equal(result.status, verdict.status === "certified" ? 0 : 1, log);

  const after = outputStat(out);
  const compare = before !== null && (checkOutput || verdict.status === "rejected");
  const { files, snapshot } = inspectOutput(out, after, compare);
  if (compare) assert.deepEqual(snapshot, before, checkOutput ? "recheck changed output" : "refusal changed output");
  if (verdict.status === "rejected" && !existed) assert.equal(after, undefined, "refusal created the output path");
  if (verdict.status === "certified") assert(files.length > 0, "certified split emitted no files");

  return {
    status: verdict.status === "certified" ? "certified" : "refused",
    scope: verdict.scope ?? null,
    guarantee: verdict.guarantee ?? null,
    reason: verdict.reason ?? null,
    reasonCode: verdict.reason_code ?? null,
    files: verdict.status === "certified" ? files : [],
    stdout: result.stdout,
    stderr: result.stderr,
    log,
    verdict,
  };
}
