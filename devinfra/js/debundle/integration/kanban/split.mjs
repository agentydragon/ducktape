// Split the published Kanban bundle with the spec in `spec/`: `split OUTPUT REPORT`, both absolute paths.
import { spawnSync } from "node:child_process";
import { readdirSync, writeFileSync } from "node:fs";
import path from "node:path";

const [output, report] = process.argv.slice(2);
const assets = path.join(process.env.KANBAN_WEB_UI, "assets");

/** The file of one chunk. The build puts a content hash in its name. */
function chunkFile(prefix) {
  const files = readdirSync(assets).filter((name) => name.startsWith(`${prefix}-`) && name.endsWith(".js"));
  if (files.length !== 1) throw new Error(`expected one ${prefix} chunk in ${assets}, found ${files.length}`);
  return files[0];
}

const main = chunkFile("index");
const args = [
  "--equivalence-only",
  "--renames=on",
  "--spec-config",
  path.join(process.env.KANBAN_SPEC, "config.yaml"),
  "--modules-root",
  path.join(process.env.KANBAN_SPEC, "modules"),
  "--chunk",
  `main=${main}`,
  "--chunk",
  `xterm=${chunkFile("xterm-vendor")}`,
  path.join(assets, main),
  output,
];
const started = performance.now();
const result = spawnSync(process.env.DEBUNDLE, args, { encoding: "utf8", maxBuffer: 1 << 30 });
if (result.error) throw result.error;
if (!result.stdout) throw new Error(`debundle printed no verdict: ${result.signal ?? result.status} ${result.stderr}`);
const elapsedMs = Math.round(performance.now() - started);
writeFileSync(report, JSON.stringify({ elapsedMs, verdict: JSON.parse(result.stdout) }));
