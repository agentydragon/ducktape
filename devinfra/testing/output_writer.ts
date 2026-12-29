/// <reference types="node" />
import { createHash } from "node:crypto";
import * as fs from "node:fs";
import { basename, join } from "node:path";

interface FileOutput {
  caseId: string;
  role: string;
  source: string;
  checkpoint?: string | null;
  label?: string;
  title?: string;
}

// See devinfra/pr_visuals/docs/test_output_protocol.md and BoundTestOutputs.publish_file.
export function publishFile(
  outputDir: string,
  { caseId, role, source, checkpoint = null, label, title }: FileOutput
): string {
  const suffix = basename(source).replace(/^\.+/, "").split(".").slice(1).join(".");
  if (!/^[a-zA-Z0-9]+(?:[._-][a-zA-Z0-9]+)*$/.test(suffix)) throw new Error("Invalid file suffix: " + source);
  if (!caseId || !role || checkpoint === "" || label?.trim() === "" || title?.trim() === "")
    throw new Error("Empty test output metadata");
  const key = createHash("sha256")
    .update(JSON.stringify([caseId, checkpoint, role]))
    .digest("hex");
  const root = join(outputDir, "test-outputs");
  for (const dir of [root, join(root, "files"), join(root, "records")]) {
    fs.mkdirSync(dir, { recursive: true });
    if (!fs.lstatSync(dir).isDirectory()) throw new Error("Invalid test output directory: " + dir);
  }
  const path = `files/${key}.${suffix}`;
  const record = { schema: "ducktape.test-output.v1", case_id: caseId, checkpoint, role, path, label, title };
  const payload = join(root, path);
  const stage = fs.mkdtempSync(join(root, ".stage-"));
  try {
    fs.copyFileSync(source, join(stage, "payload"));
    fs.writeFileSync(join(stage, "record"), JSON.stringify(record));
    fs.linkSync(join(stage, "payload"), payload);
    try {
      // The record claims the identity even if competing files have different suffixes.
      fs.linkSync(join(stage, "record"), join(root, "records", key + ".json"));
    } catch (error) {
      fs.unlinkSync(payload);
      throw error;
    }
    return payload;
  } finally {
    fs.rmSync(stage, { recursive: true, force: true });
  }
}
