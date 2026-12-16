import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { build, version } from "esbuild";
import { replay } from "../operations_ladder/replay.mjs";

const manifest = fileURLToPath(import.meta.resolve("yaml/package.json"));
assert.equal(JSON.parse(readFileSync(manifest, "utf8")).version, "2.9.1");
assert.equal(version, "0.28.2");

// The complete ESM entry includes both the named exports and the default namespace.
const { outputFiles } = await build({
  absWorkingDir: path.dirname(manifest),
  entryPoints: ["./browser/index.js"],
  bundle: true,
  minify: true,
  format: "esm",
  platform: "neutral",
  target: "es2022",
  write: false,
});

function consume(api) {
  const config = api.parse("port: 80\nfeatures: [true, false]\n");
  const text = api.stringify(config);
  return {
    exports: Object.keys(api),
    parsed: JSON.stringify(config),
    text,
    roundTrip: JSON.stringify(api.default.parse(text)),
  };
}

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "yaml-"));
const { verdict, graph } = await replay(
  output,
  "yaml",
  outputFiles[0].text,
  "c63ef1b6ffb75c99c50206a440339617d53ead07f3d59e1f3bacdce30c5de392",
  consume,
  import.meta.dirname
);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.ok(graph.modules.size > 1, "entry did not load a split");
