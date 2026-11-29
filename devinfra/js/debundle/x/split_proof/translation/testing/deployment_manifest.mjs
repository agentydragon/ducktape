import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

/** Write a deployment manifest for one captured chunk. */
export function writeDeployment(source, placement, out, certificate = path.resolve(out) + ".certificate.json") {
  const plan = JSON.parse(readFileSync(placement, "utf8"));
  const resolved = Object.hasOwn(plan, "chunk_id");
  const entry = resolved ? path.basename(source) : plan.entry;
  const chunk = {
    logical_path: entry,
    source_file: path.resolve(source),
  };
  const manifest = path.resolve(out) + ".deployment.json";
  writeFileSync(
    manifest,
    JSON.stringify({
      entry,
      chunks: [chunk],
      placement: path.resolve(placement),
      certificate: path.resolve(certificate),
    })
  );
  return manifest;
}
