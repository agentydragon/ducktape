import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, readdirSync, symlinkSync, unlinkSync, writeFileSync } from "node:fs";
import { writeDeployment } from "../testing/deployment_manifest.mjs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = path.join(process.env.TEST_TMPDIR, "staged-ast-gate");
const source = path.join(root, "source.mjs");
const spec = path.join(root, "spec.json");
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

function writeCertificate(name, contents) {
  const certificate = path.join(root, name + ".json");
  writeFileSync(certificate, JSON.stringify(contents));
  return certificate;
}

const controlCertificate = writeCertificate("control", {
  plan: { entry: "entry.mjs", modules: [{ name: "entry.mjs", stmts: [0], imports: [], exports: [] }] },
});

function invoke(args) {
  const result = spawnSync(process.env.LOWERSPLIT, args, { encoding: "utf8", env });
  assert.ifError(result.error);
  const verdict = JSON.parse(result.stdout);
  assert.equal(result.status, verdict.status === "certified" ? 0 : 1, result.stdout + result.stderr);
  return { ...result, verdict };
}

function run(sourceFile, specFile, dest, args = []) {
  const manifest = writeDeployment(sourceFile, specFile, dest);
  return invoke([manifest, dest, "--certificate", controlCertificate, ...args]);
}

// This previously required generated per-input proofs, including the large AST gate.
const payload = "x".repeat(220_000);
writeFileSync(path.join(root, "provider.mjs"), "export {};\n");
writeFileSync(
  source,
  `import "./provider.mjs";\nlet count = 0;\nconst hostType = typeof window;\nconst payload = ${JSON.stringify(payload)};\nexport { count, hostType, payload };\n`
);
writeFileSync(spec, JSON.stringify({ entry: "entry.mjs", modules: { "entry.mjs": ["#0", "#1", "#2", "#3", "#4"] } }));
mkdirSync(out);
const sentinel = path.join(out, "sentinel.bin");
const original = Buffer.from([0, 19, 127, 255]);
writeFileSync(sentinel, original);
const denied = run(source, spec, out, ["--require", "normal-completion"]);
assert.equal(denied.verdict.status, "rejected", denied.stdout + denied.stderr);
assert.equal(denied.verdict.reason_code, "certificate_rejected", denied.stdout + denied.stderr);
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
const deniedReadback = run(source, spec, readbackOut, ["--require", "normal-completion", "--check-output"]);
assert.equal(deniedReadback.verdict.status, "rejected", deniedReadback.stdout + deniedReadback.stderr);
assert.equal(deniedReadback.verdict.reason_code, "certificate_rejected", deniedReadback.stdout + deniedReadback.stderr);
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
for (const flags of [[], ["--require", "all-outcomes"]]) {
  const refused = run(source, spec, fresh, flags);
  assert.equal(refused.verdict.reason_code, "certificate_rejected", refused.stdout);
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
    process.env.SPLIT_DIAGNOSTIC,
    [manifest, diagnosticOut, "--plan", report, ...(force ? ["--force"] : [])],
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

// Verify the committed certificates through the normal command.
const fixture = (file) => fileURLToPath(new URL("./fixtures/ordered_plan/" + file, import.meta.url));
const published = path.join(root, "certificate-output");
const deployment = fixture("deployment.json");
const base = [deployment, published, "--require", "all-outcomes"];
const handwritten = fixture("certificate.json");
const { plan } = JSON.parse(readFileSync(handwritten));
const absent = path.join(root, "absent-deployment.json");
for (const args of [
  [absent, published],
  [absent, published, "--certificate"],
  [absent, published, "--certificate", handwritten, "--certificate", handwritten],
  [absent, published, "--certificate", handwritten, "--unknown-option"],
  ["-x", published, "--certificate", handwritten],
]) {
  const invalid = spawnSync(process.env.LOWERSPLIT, args, { encoding: "utf8", env });
  assert.ifError(invalid.error);
  assert.equal(invalid.status, 2, invalid.stdout + invalid.stderr);
  assert.equal(invalid.stdout, "");
  assert.match(invalid.stderr, /usage:.*--certificate/i);
  assert(!existsSync(published));
}

function changedPlan(name, change) {
  const mutated = structuredClone(plan);
  change(mutated.modules);
  return writeCertificate(name, { plan: mutated });
}

const duplicate = path.join(root, "duplicate-key.json");
writeFileSync(duplicate, readFileSync(handwritten, "utf8").replace('"stmts":', '"\\u0073tmts": [], "stmts":'));

// Every plan here has the same set of files as the good plan. The schedule
// mutation swaps two independent declarations, so it tests exact order.
for (const [certificate, reason] of [
  [writeCertificate("tag-only", { rule: "named-declarations" }), /certificate|plan/],
  [duplicate, /duplicate certificate key: stmts/],
  [changedPlan("wrong-input", ([entry]) => (entry.imports[0][1] = ["offset"])), /source-unit plan is invalid/],
  [
    changedPlan("wrong-owner", ([, left, right]) => ([left.stmts, right.stmts] = [right.stmts, left.stmts])),
    /source-unit plan is invalid/,
  ],
  [changedPlan("wrong-schedule", ([entry]) => entry.imports.reverse()), /original source ordinal in order/],
]) {
  const refused = invoke([...base, "--certificate", certificate]);
  assert.equal(refused.verdict.status, "rejected", refused.stdout + refused.stderr);
  assert.equal(refused.verdict.reason_code, "certificate_rejected", refused.stdout + refused.stderr);
  assert.match(refused.verdict.reason, reason);
  assert(!existsSync(published));
}

const duplicateManifest = writeDeployment(
  fixture("source.mjs"),
  fixture("placement.json"),
  path.join(root, "duplicate-manifest")
);
writeFileSync(
  duplicateManifest,
  readFileSync(duplicateManifest, "utf8").replace('"entry":', '"entry": "other.mjs", "entry":')
);
const rejectedManifest = invoke([duplicateManifest, published, "--certificate", handwritten]);
assert.equal(rejectedManifest.verdict.reason_code, "certificate_rejected");
assert.match(rejectedManifest.verdict.reason, /duplicate deployment manifest key: entry/);
assert(!existsSync(published));

const accepted = [...base, "--certificate", handwritten];
const emitted = invoke(accepted);
assert.equal(emitted.verdict.status, "certified", emitted.stdout + emitted.stderr);
assert.equal(emitted.verdict.scope, "ordered-plan");
assert.equal(emitted.verdict.guarantee, "all-outcomes");
assert.equal(emitted.verdict.strategy, "compiled-constructor");
const publishedEntry = path.join(published, "entry.mjs");
const entryText = readFileSync(publishedEntry, "utf8");
assert.match(entryText, /const value = seed/);
assert.equal(invoke([...accepted, "--check-output"]).status, 0);

// A symlink followed by ".." names the physical parent of its target.
const lexicalParent = path.join(root, "lexical-parent");
const physicalParent = path.join(root, "physical-parent");
mkdirSync(lexicalParent);
mkdirSync(path.join(physicalParent, "child"), { recursive: true });
symlinkSync(path.join(physicalParent, "child"), path.join(lexicalParent, "link"));
const viaAlias = [deployment, lexicalParent + "/link/../proof", "--certificate", handwritten];
assert.equal(invoke(viaAlias).verdict.status, "certified");
assert.equal(readFileSync(path.join(physicalParent, "proof", "entry.mjs"), "utf8"), entryText);
assert.deepEqual(readdirSync(lexicalParent), ["link"]);
assert.equal(invoke([...viaAlias, "--check-output"]).verdict.status, "certified");

const alternate = fixture("alternate-certificate.json");
const alternateOutput = path.join(root, "alternate-output");
const alternateArgs = [deployment, alternateOutput, "--certificate", alternate, "--require", "all-outcomes"];
assert.equal(invoke(alternateArgs).verdict.status, "certified");
assert.equal(invoke([...alternateArgs, "--check-output"]).verdict.status, "certified");
const alternateEntry = path.join(alternateOutput, "entry.mjs");
assert.equal((await import(pathToFileURL(alternateEntry))).value, 7);
assert.match(readFileSync(alternateEntry, "utf8"), /import \{\s*seedAlias as seed\s*\}/);
assert.equal(
  invoke([deployment, alternateOutput, "--certificate", handwritten, "--check-output"]).verdict.status,
  "rejected"
);

const tampered = entryText.replace("value = seed", "value = 7");
assert.notEqual(tampered, entryText);
writeFileSync(publishedEntry, tampered);
const deniedTamper = invoke([...accepted, "--check-output"]);
assert.equal(deniedTamper.verdict.status, "rejected");
assert.match(deniedTamper.verdict.reason, /differs from its generated ESTree/);
assert.equal(readFileSync(publishedEntry, "utf8"), tampered);

// Readback is read-only on successful and rejected artifact checks.
writeFileSync(publishedEntry, entryText);
const extra = path.join(published, "unrelated.mjs");
writeFileSync(extra, "");
assert.equal(invoke([...accepted, "--check-output"]).verdict.status, "rejected");
assert(existsSync(extra));
unlinkSync(extra);
assert.equal(invoke([...accepted, "--check-output"]).verdict.status, "certified");
assert(!existsSync(leanMarker), "certificate verification invoked lean from PATH");
