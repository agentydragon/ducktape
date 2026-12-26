import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { parseModule } from "../native_js/parse_module.mjs";
import { certifyEquivalence, certifyStartup, previewAfterRefusal, strictRefusal } from "./check_move.mjs";

const fixtures = path.join(import.meta.dirname, "fixtures/cli");

// Each attempt uses the same authored inputs and a fresh, absent destination.
// A previous success must never mask a refusal that published files.
export function runSpec(
  name,
  {
    entry = "entry.mjs",
    config = "config.yaml",
    ecmascript = false,
    host = ecmascript ? { builtins: ["ecmascript"] } : undefined,
    equivalence = false,
    flags = [],
    chunks = [],
    modules,
    expected = 0,
    preview,
  } = {}
) {
  const root = path.join(fixtures, name);
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "cli-"));
  const out = path.join(tmp, "out");
  let source = path.join(root, entry);
  // Parser-negative fixtures are stored as text, outside the valid-module corpus.
  if (existsSync(source + ".txt")) {
    source = path.join(tmp, entry);
    copyFileSync(path.join(root, entry + ".txt"), source);
  }
  const manifest = path.join(tmp, "selectors.json");
  if (modules) writeFileSync(manifest, JSON.stringify(modules.map((file) => path.join(root, "modules", file))));
  let spec = path.join(root, config);
  if (host) {
    const text = readFileSync(spec, "utf8");
    spec = path.join(tmp, "config.yaml");
    writeFileSync(spec, `${text}\nhost: ${JSON.stringify(host)}\n`);
  }
  const args = [
    ...(equivalence || host ? [] : ["--deployment", path.join(fixtures, "deployment.json")]),
    "--lower-all",
    ...flags,
    "--spec-config",
    spec,
    "--modules-root",
    path.join(root, "modules"),
    "--chunk",
    "main=" + entry,
    ...(modules ? ["--modules-manifest", manifest] : []),
    ...chunks.flatMap((chunk) => ["--chunk", chunk]),
    source,
    out,
  ];
  const verdict = preview
    ? previewAfterRefusal(args, preview)
    : equivalence
      ? certifyEquivalence(args, expected, equivalence)
      : expected === 1
        ? strictRefusal(args)
        : certifyStartup(args, expected);
  return {
    entry: source,
    out,
    verdict,
    importOutput: (relative = entry) => import(pathToFileURL(path.join(out, relative)).href),
    ast: (relative) => parseModule(path.join(out, relative)),
  };
}
