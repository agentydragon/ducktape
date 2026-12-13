import { createRequire } from "node:module";
import path from "node:path";
import { build } from "esbuild";
import { entryGraph, isolatedHost } from "../entry_graph.mjs";
import { replay } from "./replay.mjs";

const require = createRequire(import.meta.url);

export async function replaySemver(output) {
  const entry = require.resolve("semver");
  const bundle = await build({
    absWorkingDir: path.dirname(entry),
    entryPoints: [path.basename(entry)],
    bundle: true,
    format: "esm",
    platform: "node",
    target: "es2022",
    write: false,
  });
  return replay(
    output,
    "semver",
    bundle.outputFiles[0].text,
    "6ee45bde19d9aea79d4614e4cba31a7cad27dabf3b93d418803593ca65789d4e",
    (entryModule) => {
      const api = entryModule.default;
      return [api.satisfies("2.4.1", "^2.3.0"), api.satisfies("3.0.0", "^2.3.0")];
    },
    { flags: isolatedHost, load: entryGraph }
  );
}
