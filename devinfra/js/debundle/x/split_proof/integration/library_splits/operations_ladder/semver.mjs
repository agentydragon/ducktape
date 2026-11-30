import assert from "node:assert/strict";
import { createRequire } from "node:module";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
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
  const result = await replay(
    output,
    "semver",
    bundle.outputFiles[0].text,
    "6ee45bde19d9aea79d4614e4cba31a7cad27dabf3b93d418803593ca65789d4e",
    ({ default: api }) => {
      assert.equal(api.SEMVER_SPEC_VERSION, "2.0.0");
      assert.equal(api.satisfies("2.4.1", "^2.3.0"), true);
      assert.equal(api.satisfies("3.0.0", "^2.3.0"), false);
      // The coercion regex uses MAX_SAFE_COMPONENT_LENGTH from internal/constants.js.
      assert.equal(api.coerce("v1234567890123456.2.3")?.version, "1234567890123456.2.3");
      assert.equal(api.coerce("v12345678901234567.2.3")?.version, "2.3.0");
      return Object.keys(api).sort();
    }
  );
  if (result.verdict.status === "accepted") {
    assert.deepEqual(result.verdict.modules.toSorted(), [
      "entry.mjs",
      "internal/constants.mjs",
      "internal/debug.mjs",
      "internal/re.mjs",
      "runtime.mjs",
    ]);
    const load = (name) => import(pathToFileURL(path.join(result.out, name)));
    const { default: api } = await load("entry.mjs");
    const { require_constants } = await load("internal/constants.mjs");
    const { require_re } = await load("internal/re.mjs");
    const { re, src, t } = require_re();
    assert.equal(api.RELEASE_TYPES, require_constants().RELEASE_TYPES);
    assert.equal(api.re, re);
    assert.equal(api.src, src);
    assert.equal(api.tokens, t);
  }
  return result;
}
