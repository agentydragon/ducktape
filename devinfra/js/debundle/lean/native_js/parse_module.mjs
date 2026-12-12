import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";

export function parseModule(file) {
  const program = JSON.parse(
    execFileSync(process.env.NATIVE_JS, ["parse", file], { encoding: "utf8", maxBuffer: 64 * 1024 * 1024 })
  );
  assert.equal(program.sourceText, readFileSync(file, "utf8"));
  return program;
}
