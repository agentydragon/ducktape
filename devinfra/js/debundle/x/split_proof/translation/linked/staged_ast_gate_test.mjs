import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { writeDeployment } from "../testing/deployment_manifest.mjs";
import path from "node:path";

const root = path.join(process.env.TEST_TMPDIR, "staged-ast-gate");
const source = path.join(root, "source.mjs");
const spec = path.join(root, "spec.json");
const host = path.join(root, "host.json");
const out = path.join(root, "out");
mkdirSync(root, { recursive: true });
const fakeBin = path.join(root, "bin");
const leanMarker = path.join(root, "lean-invoked");
mkdirSync(fakeBin);
writeFileSync(path.join(fakeBin, "lean"), '#!/usr/bin/env bash\nprintf attempted > "$FAKE_LEAN_MARKER"\nexit 97\n', {
  mode: 0o755,
});
const env = {
  ...process.env,
  PATH: `${fakeBin}:${process.env.PATH ?? ""}`,
  FAKE_LEAN_MARKER: leanMarker,
  LEAN_PATH: path.join(root, "untrusted-imports"),
  LEAN_SRC_PATH: path.join(root, "untrusted-sources"),
  LEAN_SYSROOT: path.join(root, "untrusted-sdk"),
};

const namedCertificate = path.join(root, "named.json");
writeFileSync(namedCertificate, JSON.stringify({ rule: "named-declarations" }));

function invoke(args) {
  const result = spawnSync(process.env.LOWERSPLIT, args, { encoding: "utf8", env });
  assert.ifError(result.error);
  const verdict = JSON.parse(result.stdout);
  assert.equal(result.status, ["certified", "found"].includes(verdict.status) ? 0 : 1, result.stdout + result.stderr);
  return { ...result, verdict };
}

function run(sourceFile, specFile, dest, args = []) {
  const manifest = writeDeployment(sourceFile, specFile, dest);
  return invoke([manifest, dest, "--certificate", namedCertificate, ...args]);
}

// This previously required generated per-input proofs, including the large AST gate.
const payload = "x".repeat(220_000);
writeFileSync(path.join(root, "provider.mjs"), "export {};\n");
writeFileSync(
  source,
  `import "./provider.mjs";\nlet count = 0;\nconst hostType = typeof window;\nconst payload = ${JSON.stringify(payload)};\nexport { count, hostType, payload };\n`
);
writeFileSync(spec, JSON.stringify({ entry: "entry.mjs", modules: { "entry.mjs": ["#0", "#1", "#2", "#3", "#4"] } }));
writeFileSync(host, JSON.stringify({ profile: "browser-page" }));
mkdirSync(out);
const sentinel = path.join(out, "sentinel.bin");
const original = Buffer.from([0, 19, 127, 255]);
writeFileSync(sentinel, original);
const denied = run(source, spec, out, ["--require", "normal-completion", "--host-contract", host]);
assert.equal(denied.verdict.status, "rejected", denied.stdout + denied.stderr);
assert.equal(denied.verdict.reason_code, "no_constructed_rule", denied.stdout + denied.stderr);
assert.deepEqual(readdirSync(out), ["sentinel.bin"]);
assert.deepEqual(readFileSync(sentinel), original);

// Check an existing output tree as well as a request to publish one. The
// unchanged single-file placement lets the input be used as the disk fixture.
const readbackOut = path.join(root, "generated-only-readback");
mkdirSync(readbackOut);
writeFileSync(path.join(readbackOut, "entry.mjs"), readFileSync(source));
writeFileSync(path.join(readbackOut, "provider.mjs"), readFileSync(path.join(root, "provider.mjs")));
const readbackFiles = readdirSync(readbackOut);
const beforeReadback = readbackFiles.map((file) => readFileSync(path.join(readbackOut, file)));
const deniedReadback = run(source, spec, readbackOut, [
  "--require",
  "normal-completion",
  "--host-contract",
  host,
  "--check-output",
]);
assert.equal(deniedReadback.verdict.status, "rejected", deniedReadback.stdout + deniedReadback.stderr);
assert.equal(deniedReadback.verdict.reason_code, "no_constructed_rule", deniedReadback.stdout + deniedReadback.stderr);
assert.deepEqual(readdirSync(readbackOut), readbackFiles);
assert.deepEqual(
  readbackFiles.map((file) => readFileSync(path.join(readbackOut, file))),
  beforeReadback
);
assert(!existsSync(leanMarker), "split or check-output invoked lean from PATH");

// A literal-only nonsequential spec used to publish via closed declarations.
// Neither a weaker request nor a pre-existing matching tree permits readback.
writeFileSync(source, "export const value = 1;\n");
writeFileSync(spec, JSON.stringify({ entry: "entry.mjs", modules: { "entry.mjs": ["#0"] } }));
const fresh = path.join(root, "fresh");
for (const flags of [[], ["--require", "all-outcomes"], ["--structural"]]) {
  const refused = run(source, spec, fresh, flags);
  assert.equal(refused.verdict.reason_code, "no_constructed_rule", refused.stdout);
  assert(!existsSync(fresh));
}
mkdirSync(fresh);
const entryFile = path.join(fresh, "entry.mjs");
const entryBytes = readFileSync(source);
writeFileSync(entryFile, entryBytes);
assert.equal(run(source, spec, fresh, ["--check-output"]).verdict.status, "rejected");
assert.deepEqual(readFileSync(entryFile), entryBytes);

// Even a diagnostic whose plan passes can only write reports.
const report = path.join(root, "plan.json");
const diagnosticOut = path.join(root, "diagnostic-out");
const manifest = writeDeployment(source, spec, diagnosticOut);
for (const force of [false, true]) {
  const diagnostic = spawnSync(
    process.env.LOWERSPLIT,
    ["--diagnostic", manifest, diagnosticOut, "--plan", report, ...(force ? ["--force"] : [])],
    { encoding: "utf8", env }
  );
  assert.ifError(diagnostic.error);
  if (force) assert.notEqual(diagnostic.status, 0);
  else {
    assert.equal(diagnostic.status, 0, diagnostic.stdout + diagnostic.stderr);
    assert.deepEqual(JSON.parse(readFileSync(report)).modules["entry.mjs"], [0]);
  }
  assert(!existsSync(diagnosticOut));
}

// Search may propose an applicable rule. Only a subsequent verification can publish.
writeFileSync(source, "const a = 1; const b = 2; export const value = a;\n");
writeFileSync(
  spec,
  JSON.stringify({
    entry: "entry.mjs",
    modules: { "left.mjs": ["#0"], "right.mjs": ["#1"], "entry.mjs": ["#2"] },
    order: ["right.mjs", "left.mjs"],
    sequential: true,
  })
);
const published = path.join(root, "certificate-output");
const reordered = writeDeployment(source, spec, published);
const proposal = path.join(root, "proposal.json");
const search = invoke(["--find-certificate", reordered, proposal, "--require", "all-outcomes"]);
assert.equal(search.status, 0, search.stdout + search.stderr);
assert.deepEqual(search.verdict, { status: "found", rule: "literal-reorder" });
assert.deepEqual(JSON.parse(readFileSync(proposal)), { rule: "literal-reorder" });
assert(!existsSync(published));

const missing = invoke([reordered, published]);
assert.equal(missing.verdict.status, "rejected");
assert.match(missing.verdict.reason, /--certificate FILE is required/);
assert(!existsSync(published));
const unknown = path.join(root, "unknown.json");
writeFileSync(unknown, JSON.stringify({ rule: "no-such-rule" }));
for (const invalid of [unknown, namedCertificate]) {
  const refused = invoke([reordered, published, "--certificate", invalid, "--require", "all-outcomes"]);
  assert.equal(refused.verdict.status, "rejected", refused.stdout + refused.stderr);
  assert.equal(refused.verdict.reason_code, "no_constructed_rule", refused.stdout + refused.stderr);
  assert(!existsSync(published));
}

const accepted = [reordered, published, "--certificate", proposal, "--require", "all-outcomes"];
const emitted = invoke(accepted);
assert.equal(emitted.verdict.status, "certified", emitted.stdout + emitted.stderr);
assert.equal(emitted.verdict.scope, "literal-reorder");
const publishedEntry = path.join(published, "entry.mjs");
const entryText = readFileSync(publishedEntry, "utf8");
assert.match(entryText, /const value = a/);
assert.equal(invoke([...accepted, "--check-output"]).status, 0);
const tampered = entryText.replace("value = a", "value = 1");
assert.notEqual(tampered, entryText);
writeFileSync(publishedEntry, tampered);
const deniedTamper = invoke([...accepted, "--check-output"]);
assert.equal(deniedTamper.verdict.status, "rejected");
assert.match(deniedTamper.verdict.reason, /differs from its generated ESTree/);
assert.equal(readFileSync(publishedEntry, "utf8"), tampered);

const proposalBytes = readFileSync(proposal);
const existing = invoke(["--find-certificate", reordered, proposal]);
assert.equal(existing.status, 1);
assert.deepEqual(readFileSync(proposal), proposalBytes);
assert.equal(readFileSync(publishedEntry, "utf8"), tampered);

const refusedProposal = path.join(root, "refused-certificate.json");
writeFileSync(spec, JSON.stringify({ entry: "entry.mjs", modules: { "entry.mjs": ["#0", "#1", "#2"] } }));
assert.equal(invoke(["--find-certificate", reordered, refusedProposal]).status, 1);
assert(!existsSync(refusedProposal));
assert(!existsSync(leanMarker), "certificate search or verification invoked lean from PATH");
