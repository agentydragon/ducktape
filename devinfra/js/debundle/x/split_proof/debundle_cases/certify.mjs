// Certify the same owner assignment used for diagnostic comparison, from the JS bytes.
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { writeDeployment } from "../translation/testing/deployment_manifest.mjs";

// A certificate process parses and links a whole deployment. Keep a finite
// deadline but allow for remote CI contention during emission and disk checks.
const certificateTimeoutMs = 90_000;

function verdict(result, phase, { search = false } = {}) {
  if (result.failure) throw new Error(`${phase}: ${result.failure} after ${result.elapsedMs} ms`);
  const v = JSON.parse(result.stdout);
  if (search && result.code === 0 && v.status === "found" && typeof v.rule === "string") return { rule: v.rule };
  if (v.requested === "normal-completion") {
    if (
      !search &&
      result.code === 0 &&
      v.status === "certified" &&
      ["normal-completion", "all-outcomes"].includes(v.guarantee)
    )
      return { guarantee: v.guarantee, scope: v.scope };
    if (result.code === 1 && v.status === "rejected" && typeof v.reason === "string")
      return { blocker: v.reason, ...(v.reason_code && { code: v.reason_code }) };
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
  providers,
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
  const output = path.join(stage, "certified");
  const spec = path.join(stage, "certificate-spec.json");
  let manifest,
    entry = plan.entry;
  // Retain the directory of a nested entry and its fixed source modules.
  // Synthetic filenames live beside that entry in the same deployment.
  const deployment = providers.length > 0 && path.dirname(chunkFile) !== ".";
  if (deployment) entry = chunkFile;
  const route = (name) =>
    name === plan.entry ? entry : deployment ? path.posix.join(path.dirname(entry), name) : name;
  if (deployment) {
    const modules = Object.fromEntries(Object.entries(plan.modules).map(([name, units]) => [route(name), units]));
    writeFileSync(spec, JSON.stringify({ entry, modules, order: plan.order.map(route), privateEntryBody: true }));
    const fixed = [...new Set(providers)].map((file) => {
      if (path.isAbsolute(file) || file.split("/").some((s) => !s || s === "." || s === ".."))
        throw new Error("invalid fixed provider route: " + file);
      return { path: file, source: path.join(stage, file) };
    });
    manifest = path.join(stage, "deployment.json");
    writeFileSync(
      manifest,
      JSON.stringify({ entry, chunks: [{ path: entry, source: path.join(stage, chunkFile), spec }, ...fixed] })
    );
  } else {
    writeFileSync(spec, JSON.stringify({ ...plan, privateEntryBody: true }));
    manifest = writeDeployment(path.join(stage, chunkFile), spec, output);
  }
  const certificate = path.join(stage, "certificate.json");
  const requireArgs = ["--require", "normal-completion"];
  const refusal = (emission) => ({ outcome: existsSync(output) ? "error:refusal-output" : "rejected", emission });
  const search = verdict(
    run(lowersplit, ["--find-certificate", manifest, certificate, ...requireArgs], { timeout: certificateTimeoutMs }),
    "certificate search",
    { search: true }
  );
  if (search.blocker !== undefined) return refusal(search);

  const args = [manifest, output, "--certificate", certificate, ...requireArgs];
  const emission = verdict(run(lowersplit, args, { timeout: certificateTimeoutMs }), "emission");
  if (emission.blocker !== undefined) return refusal(emission);
  if (emission.scope !== search.rule) throw new Error("verification selected a different rule");

  const disk = verdict(run(lowersplit, [...args, "--check-output"], { timeout: certificateTimeoutMs }), "disk check");
  if (disk.blocker !== undefined) return { outcome: "error:disk", emission, disk };
  const matches = (r, expected) => !r.failure && r.code === 0 && r.stdout === expected;
  const original = matches(nodeRun("original", chunkFile, stage), originalWant);
  const emitted = matches(nodeRun("emitted", path.join(output, entry), stage), want);
  const moduleOutputs = new Map([...moduleRoutes].map(([authored, synthetic]) => [authored, route(synthetic)]));
  return {
    outcome: original && emitted ? "certified" : "error:runtime",
    emission,
    disk,
    original,
    emitted,
    entry,
    moduleOutputs,
  };
}
