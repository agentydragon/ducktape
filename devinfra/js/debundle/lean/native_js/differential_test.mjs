import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { inspect } from "node:util";
import { acorn, dump } from "../frontend/parser.mjs";

const native = process.env.NATIVE_JS;
assert.ok(native, "NATIVE_JS must point to the native parser executable");
const typed = process.env.NATIVE_JS_TYPED;
assert.ok(typed, "NATIVE_JS_TYPED must point to the typed differential executable");

function referenceProgram(source) {
  const program = dump(source, { includeOpaqueCaptures: true });
  // Lean retains the hashbang in the typed Program; the reference dumper omits it.
  if (source.startsWith("#!")) program.hashbang = source.split(/[\r\n\u2028\u2029]/, 1)[0];
  return program;
}

function comparePrograms(expected, actual) {
  const path = [];
  const expectedBinders = new Map();
  const actualBinders = new Map();

  function mismatch(want, got) {
    const describe = (value) => inspect(value, { depth: 0, maxStringLength: 140, maxArrayLength: 12 });
    throw new Error(`$${path.join("")}: expected ${describe(want)}, got ${describe(got)}`);
  }

  function binderNumber(table, id) {
    if (!Number.isSafeInteger(id) || id < 0) throw new Error(`invalid binder at $${path.join("")}: ${id}`);
    if (!table.has(id)) table.set(id, table.size);
    return table.get(id);
  }

  function visit(want, got) {
    if (Array.isArray(want)) {
      if (!Array.isArray(got)) mismatch(want, got);
      if (want.length !== got.length) {
        path.push(".length");
        mismatch(want.length, got.length);
      }
      for (let i = 0; i < want.length; i++) {
        path.push(`[${i}]`);
        visit(want[i], got[i]);
        path.pop();
      }
    } else if (want !== null && typeof want === "object") {
      if (got === null || typeof got !== "object" || Array.isArray(got)) mismatch(want, got);
      if (want.type !== got.type) {
        path.push(".type");
        mismatch(want.type, got.type);
      }
      const keys = Object.keys(want).sort();
      const actualKeys = Object.keys(got).sort();
      if (keys.length !== actualKeys.length || keys.some((key, index) => key !== actualKeys[index])) {
        mismatch(keys, actualKeys);
      }
      for (const key of keys) {
        path.push(`.${key}`);
        if (want.type === "Identifier" && key === "b") {
          visit(binderNumber(expectedBinders, want.b), binderNumber(actualBinders, got.b));
        } else {
          visit(want[key], got[key]);
        }
        path.pop();
      }
    } else if (want !== got) {
      // Lean strings hold Unicode scalar values. The dumper retains the original code units in
      // the literal key or raw template text and records ill-formed cooked template values.
      if (typeof want !== "string" || want.toWellFormed() !== got) mismatch(want, got);
    }
  }

  visit(expected, actual);
}

function nativeParse(file, command = "parse", ...options) {
  const result = spawnSync(resolve(native), [command, ...options, resolve(file)], {
    encoding: "utf8",
    maxBuffer: 256 * 1024 * 1024,
  });
  if (result.error) throw result.error;
  assert.equal(result.signal, null, `native process died on ${result.signal}`);
  return result;
}

function filesUnder(path) {
  if (!statSync(path).isDirectory()) return [path];
  const files = readdirSync(path, { recursive: true, withFileTypes: true })
    .filter((entry) => !entry.isDirectory() && /\.(m?js|mjs\.txt)$/.test(entry.name))
    .map((entry) => join(entry.parentPath, entry.name))
    .sort();
  assert.ok(files.length, `no JavaScript found under ${path}`);
  return files;
}

const syntheticFiles = ["lexical", "scopes", "modern", "lexer_lookahead"].map((name) =>
  fileURLToPath(new URL(`./testdata/${name}.mjs.txt`, import.meta.url))
);
const runfilePaths = (process.env.CORPUS_FILES ?? "").split(/\s+/).filter(Boolean);
const corpus = [...process.argv.slice(2), ...runfilePaths].flatMap(filesUnder);
if (process.env.EXCALIDRAW_OUTPUTS !== undefined) {
  const bundle = process.env.EXCALIDRAW_OUTPUTS.split(/\s+/).find((path) => basename(path) === "bundle");
  assert.ok(bundle, "EXCALIDRAW_OUTPUTS must contain the Bazel Excalidraw bundle directory");
  corpus.push(...filesUnder(bundle));
}

let matched = 0;
let bytes = 0;
for (const file of [...syntheticFiles, ...corpus]) {
  try {
    const source = readFileSync(file, "utf8");
    const expected = referenceProgram(source);
    const result = nativeParse(file);
    assert.equal(result.status, 0, result.stderr.trim());
    comparePrograms(expected, JSON.parse(result.stdout));
    bytes += Buffer.byteLength(source);
    matched++;
  } catch (error) {
    console.error(`${file}: ${error.message}`);
    process.exitCode = 1;
  }
}

const writesFile = fileURLToPath(new URL("./testdata/import_writes.mjs.txt", import.meta.url));
const typedScratch = mkdtempSync(join(process.env.TEST_TMPDIR ?? tmpdir(), "native-js-typed-differential-"));
try {
  const source = readFileSync(writesFile, "utf8");
  const referencePath = join(typedScratch, "acorn-reference.json");
  writeFileSync(referencePath, JSON.stringify(referenceProgram(source)));
  const typedResult = spawnSync(resolve(typed), [resolve(writesFile), referencePath], {
    encoding: "utf8",
    maxBuffer: 256 * 1024 * 1024,
  });
  if (typedResult.error) throw typedResult.error;
  assert.equal(typedResult.signal, null, `typed checker died on ${typedResult.signal}`);
  assert.equal(typedResult.status, 0, typedResult.stderr.trim());
  console.log("Matched import-writes Acorn reference through typed Lean entry point");

  const result = nativeParse(writesFile, "parse-with-import-writes");
  assert.equal(result.status, 0, result.stderr.trim());
  const { program, writtenImports } = JSON.parse(result.stdout);
  assert.equal(program.type, "Program");
  assert.equal(program.sourceType, "module");
  assert.ok(Array.isArray(program.body));
  assert.deepEqual(writtenImports, ["seed", "step"]);
  console.log("Matched written import names");
} catch (error) {
  console.error(`${writesFile}: ${error.message}`);
  process.exitCode = 1;
} finally {
  rmSync(typedScratch, { recursive: true, force: true });
}

const invalid = new Map([
  ["missing-expression", "const value = ;"],
  ["unterminated-regexp", "const value = /open[;"],
  ["duplicate-regexp-flag", "const value = /pattern/gg;"],
  ["unmatched-regexp-parenthesis", "const re = /(/;"],
  ["throw-line-break", "throw /*\n*/ new Error();"],
  ["nullish-logical-mix", "const value = a ?? b || c;"],
  ["optional-assignment", "obj?.prop = 1;"],
  ["top-level-return", "return 1;"],
  ["missing-const-initializer", "const x;"],
  ["strict-duplicate-parameter", "function f(x, x) {}"],
  ["duplicate-lexical-binding", "let value; const value = 1;"],
  ["undefined-local-export", "export { missing };"],
  ["duplicate-export-name", 'const a = 1, b = 2; export { a as name, b as "name" };'],
  ["duplicate-object-prototype", "const object = { __proto__: null, __proto__: null };"],
  ["continue-non-loop-label", "label: { while (true) continue label; }"],
  ["undeclared-private-name", "class C { method(object) { return object.#slot; } }"],
  ["duplicate-private-name", "class C { #slot; #slot; }"],
  ["class-field-arguments", "class C { value = arguments; }"],
  ["top-level-new-target", "const target = new.target;"],
  ["new-import-call", 'new import("./loader.js");'],
  ["new-import-member", 'new import("./loader.js").factory();'],
  ["new-super-call", "class Derived extends Base { constructor() { new super(); } }"],
  ["top-level-super", "super.property;"],
  ["super-call-in-base-constructor", "class C { constructor() { super(); } }"],
]);

let refused = 0;
const scratch = mkdtempSync(join(process.env.TEST_TMPDIR ?? tmpdir(), "native-js-differential-"));
try {
  // Parenthesized callees, optional suffixes, nested declarators and non-BMP text
  // distinguish the exact UTF-16 ranges from a surrounding statement or call.
  const source = 'function f() { const x = "😀", y = (a.b)(g(x), h?.(x))(); }';
  const file = join(scratch, "ranges.mjs");
  writeFileSync(file, source);
  const ranged = nativeParse(file, "parse", "--source-ranges");
  assert.equal(ranged.status, 0, ranged.stderr);
  const select = (program) => {
    const [x, y] = program.body[0].body.body[0].declarations;
    const outer = y.init;
    const inner = outer.callee;
    return [x, y, outer, inner, inner.arguments[0], inner.arguments[1].expression].map(({ type, start, end }) => [
      type,
      start,
      end,
    ]);
  };
  assert.deepEqual(
    select(JSON.parse(ranged.stdout)),
    select(acorn.parse(source, { ecmaVersion: "latest", sourceType: "module" }))
  );
  for (const [name, source] of invalid) {
    try {
      assert.throws(() => referenceProgram(source), SyntaxError);
      const file = join(scratch, `${name}.mjs`);
      writeFileSync(file, source);
      const result = nativeParse(file);
      assert.equal(result.status, 1, "the native parser must reject invalid syntax with exit 1");
      assert.equal(result.stdout, "", "a rejection must not publish a partial Program");
      assert.match(result.stderr, /^native-js: \S/, "a rejection must explain the error");
      refused++;
    } catch (error) {
      console.error(`${name}: ${error.message}`);
      process.exitCode = 1;
    }
  }
} finally {
  rmSync(scratch, { recursive: true, force: true });
}

console.log(`Matched ${matched}/${syntheticFiles.length + corpus.length} modules (${bytes} bytes)`);
console.log(`Rejected ${refused}/${invalid.size} invalid modules`);
