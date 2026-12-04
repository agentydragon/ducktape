import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { parse } from "acorn";
import { build } from "esbuild";
import { replay } from "./replay.mjs";

const require = createRequire(import.meta.url);

// Discard only spelling and offsets when comparing declarations across the ESTree printer.
function statements(source) {
  const { body } = parse(source, { sourceType: "module", ecmaVersion: 2022 });
  return JSON.parse(JSON.stringify(body, (key, value) => (["start", "end", "raw"].includes(key) ? undefined : value)));
}

function checkPlacement(source, inputs, { out, verdict }) {
  const body = statements(source);
  // In the pinned bundle esbuild records the upstream path in each __commonJS
  // factory's method key. The metafile independently enumerates the bundled inputs.
  const wrappers = new Map();
  for (const stmt of body.slice(2, -1)) {
    const init = stmt.declarations[0].init;
    assert.equal(init.callee.name, "__commonJS");
    const input = init.arguments[0].properties[0].key.value;
    assert.ok(!wrappers.has(input), input);
    wrappers.set(input, stmt);
  }
  assert.deepEqual([...wrappers.keys()].sort(), inputs.toSorted());

  const expected = new Map([
    ["runtime.mjs", body.slice(0, 2)],
    ["entry.mjs", body.slice(-1)],
  ]);
  for (const [input, stmt] of wrappers) {
    expected.set(input.replace(/\.js$/, ".mjs"), [stmt]);
  }
  assert.deepEqual(verdict.modules.toSorted(), [...expected.keys()].sort());
  for (const [file, original] of expected) {
    const emitted = statements(readFileSync(path.join(out, file), "utf8"));
    const executable = emitted.filter(
      (stmt) => stmt.type !== "ImportDeclaration" && !(stmt.type === "ExportNamedDeclaration" && !stmt.declaration)
    );
    assert.deepEqual(executable, original, file);
  }
}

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
    metafile: true,
  });
  const result = await replay(
    output,
    "semver",
    bundle.outputFiles[0].text,
    "6ee45bde19d9aea79d4614e4cba31a7cad27dabf3b93d418803593ca65789d4e",
    (entryModule) => {
      assert.deepEqual(Object.keys(entryModule), ["default"]);
      const api = entryModule.default;
      assert.equal(api.SEMVER_SPEC_VERSION, "2.0.0");
      assert.equal(api.satisfies("2.4.1", "^2.3.0"), true);
      assert.equal(api.satisfies("3.0.0", "^2.3.0"), false);
      // The coercion regex uses MAX_SAFE_COMPONENT_LENGTH from internal/constants.js.
      assert.equal(api.coerce("v1234567890123456.2.3")?.version, "1234567890123456.2.3");
      assert.equal(api.coerce("v12345678901234567.2.3")?.version, "2.3.0");
      const range = new api.Range("^2.3.0");
      assert.ok(range.set[0][0] instanceof api.Comparator);
      assert.ok(range.test(new api.SemVer("2.4.1")));
      return Object.keys(api).sort();
    }
  );
  if (result.verdict.status === "accepted") {
    checkPlacement(bundle.outputFiles[0].text, Object.keys(bundle.metafile.inputs), result);
    const load = (name) => import(pathToFileURL(path.join(result.out, name)));
    const { default: api } = await load("entry.mjs");
    const { require_index } = await load("index.mjs");
    const { require_range } = await load("classes/range.mjs");
    const { require_comparator } = await load("classes/comparator.mjs");
    assert.equal(api, require_index());
    assert.equal(api.Range, require_range());
    assert.equal(api.Comparator, require_comparator());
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
