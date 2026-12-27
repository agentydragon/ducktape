import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { pathToFileURL } from "node:url";

export function observeModule(file, ...preloads) {
  // Keep console output on stdout and record the import outcome separately.
  const probe = [
    "try {",
    "  const namespace = await import(process.argv[1]);",
    "  process.stderr.write(JSON.stringify({ exports: { ...namespace } }));",
    "} catch (error) {",
    "  process.stderr.write(JSON.stringify({ error: error.name }));",
    "}",
  ].join("\n");
  const loader = preloads.flatMap((file) => ["--import", pathToFileURL(file).href]);
  const result = spawnSync(
    process.execPath,
    [...loader, "--input-type=module", "-e", probe, pathToFileURL(file).href],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  return { output: result.stdout, ...JSON.parse(result.stderr) };
}
