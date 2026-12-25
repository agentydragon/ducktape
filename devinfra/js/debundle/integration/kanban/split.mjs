// Split the published Kanban bundle by source file: `split OUTPUT REPORT`, both absolute paths.
import { spawnSync } from "node:child_process";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { sourceLayout } from "./source_layout.mjs";

const [output, report] = process.argv.slice(2);
const assets = path.join(process.env.KANBAN_WEB_UI, "assets");
const [chunk, ...others] = readdirSync(assets).filter((name) => /^index-.*\.js$/.test(name));
if (!chunk || others.length > 0) throw new Error(`expected one entry chunk in ${assets}`);

const layout = sourceLayout(
  chunk,
  readFileSync(path.join(assets, chunk), "utf8"),
  JSON.parse(readFileSync(path.join(assets, `${chunk}.map`), "utf8"))
);
const operations = `${report}.operations.json`;
writeFileSync(operations, JSON.stringify(layout.operations));
const started = performance.now();
const result = spawnSync(process.env.DEBUNDLE, ["--equivalence-only", path.join(assets, chunk), operations, output], {
  encoding: "utf8",
  maxBuffer: 1 << 30,
});
if (result.error) throw result.error;
if (!result.stdout) throw new Error(`debundle printed no verdict: ${result.signal ?? result.status} ${result.stderr}`);
const elapsedMs = Math.round(performance.now() - started);
writeFileSync(report, JSON.stringify({ chunk, files: layout.files, elapsedMs, verdict: JSON.parse(result.stdout) }));
