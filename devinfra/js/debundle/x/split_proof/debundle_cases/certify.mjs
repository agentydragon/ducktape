// Certify the same owner assignment used for diagnostic comparison, from the JS bytes.
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { writeDeployment } from "../translation/testing/deployment_manifest.mjs";

// A certificate process parses and links a whole deployment. Keep a finite
// deadline but allow for remote CI contention during emission and disk checks.
const certificateTimeoutMs = 90_000;

function verdict(result, phase) {
  if (result.failure) throw new Error(`${phase}: ${result.failure} after ${result.elapsedMs} ms`);
  const v = JSON.parse(result.stdout);
  if (v.requested === "all-outcomes") {
    if (result.code === 0 && v.status === "certified" && v.guarantee === "all-outcomes")
      return { guarantee: v.guarantee, scope: v.scope };
    if (result.code === 1 && v.status === "rejected" && typeof v.reason === "string")
      return { blocker: v.reason, code: v.reason_code };
  }
  throw new Error("inconsistent lowersplit status or verdict: " + result.stdout);
}

export function certify({
  stage,
  chunkFile,
  plan,
  resolvedUnits,
  moduleRoutes = new Map(),
  want,
  originalWant = want,
  certificate,
  run,
  lowersplit,
  nodeRun,
}) {
  // The authored Lean request only carries ownership and priority. A
  // nonidentity member mapping would be lost before planning or readback.
  const renames = resolvedUnits.flatMap(({ ordinal, owner, members }) =>
    Object.entries(members ?? {})
      .filter(([binding, readable]) => binding !== readable)
      .map(([binding, readable]) => ({ ordinal, owner, binding, readable }))
  );
  if (renames.length) {
    return {
      outcome: "rejected",
      emission: {
        blocker: "the ordinary certificate spec cannot express authored member renames",
        code: "untranslated_member_rename",
        renames,
      },
    };
  }
  if (!certificate || !existsSync(certificate)) return { outcome: "missing-certificate" };

  const output = path.join(stage, "certified");
  const spec = path.join(stage, "certificate-spec.json");
  const entry = plan.entry;
  writeFileSync(spec, JSON.stringify({ ...plan, sequential: true }));
  const manifest = writeDeployment(path.join(stage, chunkFile), spec, output);
  const args = [manifest, output, "--certificate", certificate, "--require", "all-outcomes"];
  const refusal = (emission) => ({ outcome: existsSync(output) ? "error:refusal-output" : "rejected", emission });
  const emission = verdict(run(lowersplit, args, { timeout: certificateTimeoutMs }), "emission");
  if (emission.blocker !== undefined) return refusal(emission);

  const disk = verdict(run(lowersplit, [...args, "--check-output"], { timeout: certificateTimeoutMs }), "disk check");
  if (disk.blocker !== undefined) return { outcome: "error:disk", emission, disk };
  const matches = (r, expected) => !r.failure && r.code === 0 && r.stdout === expected;
  const original = matches(nodeRun("original", chunkFile, stage), originalWant);
  const emitted = matches(nodeRun("emitted", path.join(output, entry), stage), want);
  return {
    outcome: original && emitted ? "certified" : "error:runtime",
    emission,
    disk,
    original,
    emitted,
    entry,
    moduleOutputs: moduleRoutes,
  };
}
