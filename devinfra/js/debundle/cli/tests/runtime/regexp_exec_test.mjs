import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, renameSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";

function sourceString(value) {
  return `String.fromCharCode(${Array.from({ length: value.length }, (_, index) => value.charCodeAt(index)).join(",")})`;
}

// Move the actual RegExp object. The consumer checks every observation during
// startup, then Node reads the public values from each graph in a fresh process.
function check(pattern, body, expected, { refusal, error, cause } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "regexp-exec-"));
  const input = path.join(root, "entry.mjs");
  const config = path.join(root, "config.yaml");
  const modulesRoot = path.join(root, "modules");
  const out = path.join(root, "out");
  mkdirSync(modulesRoot);
  mkdirSync(path.join(modulesRoot, "main"));
  writeFileSync(path.join(root, "provider.mjs"), "export const present = true;");
  writeFileSync(input, `import { present } from "./provider.mjs";\nconst re = ${pattern};\n` + body);
  writeFileSync(
    config,
    [
      "main_chunk_id: main",
      "inputs: { root: ., js_list_path: js-files.txt }",
      'host: { builtins: ["ecmascript"] }',
      "chunks:",
      "  main:",
      "    module_roots: [main]",
      "    unassigned_mode: { kind: inline_in_entry }",
      "    import_order: [matcher]",
      "    imports: [{ module: matcher }, { chunk: provider }]",
      "  provider:",
      "    unassigned_mode: { kind: inline_in_entry }",
      "    import_order: []",
      "    imports: []",
      "",
    ].join("\n")
  );
  writeFileSync(
    path.join(modulesRoot, "main", "matcher.yaml"),
    "imports: []\nmembers:\n  - selector: { binding: { name: re } }\n"
  );
  const original = observeModule(input);
  assert.deepEqual(original, error ? { error, output: "" } : { exports: expected, output: "" });
  const run = runDebundle([
    "--spec-config",
    config,
    "--modules-root",
    modulesRoot,
    "--chunk",
    "main=entry.mjs",
    "--chunk",
    "provider=provider.mjs",
    input,
    out,
  ]);
  assert.equal(run.status, refusal || error ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  if (refusal || error) {
    assert.equal(existsSync(out), false);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(verdict.reference.end, refusal || cause ? "stopped" : "threw", run.stdout);
    if (cause) assert.equal(verdict.reference.cause, cause, run.stdout);
    if (refusal) assert.match(verdict.reference.reason, refusal);
    return;
  }
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/matcher.mjs", "provider.mjs"]);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  return out;
}

test("round-tripping a slash class through source does not authorize exec", () => {
  check(
    "/[/]/",
    'export const value = new RegExp(re.source).exec("/")[0];',
    { value: "/" },
    { refusal: /unsupported RegExp exec pattern/ }
  );
});

test("a nonempty suffix uses UTF-16 offsets and ignores a numeric lastIndex without writing it", async () => {
  const out = check(
    "/[^:]+$/",
    `
    re.lastIndex = 8;
    Object.defineProperty(re, "lastIndex", { writable: false });
    if (re.exec("") !== null || re.exec("end:") !== null) throw 1;
    const m = re.exec("😀:one:two");
    if (m.length !== 1 || m[0] !== "two" || m.index !== 7 || m.input !== "😀:one:two") throw 2;
    if (m.groups !== undefined || re.lastIndex !== 8 || m === re.exec(m.input)) throw 3;
    export const result = [m[0], m.index, re.lastIndex];
  `,
    { result: ["two", 7, 8] }
  );
  // A copied original with an unused matcher would still load here.
  renameSync(path.join(out, "main", "matcher.mjs"), path.join(out, "main", "detached.mjs"));
  await assert.rejects(import(pathToFileURL(path.join(out, "entry.mjs"))), { code: "ERR_MODULE_NOT_FOUND" });
});

test("global exec resumes after the previous capture and resets lastIndex on failure", () => {
  check(
    "/([a-z]+)/g",
    `
    re.lastIndex = 1.9;
    const first = re.exec("abc😀de!");
    if (first[1] !== "bc" || first.index !== 1 || re.lastIndex !== 3) throw 1;
    const second = re.exec(first.input);
    if (second[0] !== "de" || second.index !== 5 || re.lastIndex !== 7) throw 2;
    if (re.exec(first.input) !== null || re.lastIndex !== 0) throw 3;
    re.lastIndex = 40;
    if (re.exec("abc") !== null || re.lastIndex !== 0) throw 4;
    export const result = [first[1], second[1], second.index, re.lastIndex];
  `,
    { result: ["bc", "de", 5, 0] }
  );
});

test("sticky exec does not skip a mismatch or consult shadowing source and flag properties", () => {
  check(
    "/[^,]+/y",
    `
    Object.defineProperty(re, "source", { get() { throw 1; } });
    Object.defineProperty(re, "sticky", { value: false });
    re.lastIndex = 1;
    if (re.exec("a,b") !== null || re.lastIndex !== 0) throw 2;
    re.lastIndex = 2;
    const m = re.exec("a,b");
    if (m[0] !== "b" || m.index !== 2 || re.lastIndex !== 3) throw 3;
    export const result = [m[0], m.index, re.lastIndex];
  `,
    { result: ["b", 2, 3] }
  );
});

test("anchored matches retain optional capture slots and zero-width exec does not advance", () => {
  check(
    String.raw`/^(a|ab)(\d+)(X)?$|^$/g`,
    `
    const m = re.exec("ab42");
    if (m.length !== 4 || m[1] !== "ab" || m[2] !== "42" || m[3] !== undefined || !(3 in m)) throw 1;
    if (re.lastIndex !== 4 || re.exec("ab42") !== null || re.lastIndex !== 0) throw 2;
    const empty = re.exec("");
    if (empty[0] !== "" || empty.index !== 0 || re.lastIndex !== 0) throw 3;
    export const result = [m[1], m[2], empty[0], re.lastIndex];
  `,
    { result: ["ab", "42", "", 0] }
  );
});

test("a sticky suffix must start at the requested code unit, including inside a surrogate pair", () => {
  check(
    "/([^.]+)$/gy",
    String.raw`
    if (re.exec("a.😀") !== null || re.lastIndex !== 0) throw 1;
    re.lastIndex = 3;
    const m = re.exec("a.😀");
    if (m.index !== 3 || m[1].length !== 1 || m[1].charCodeAt(0) !== 0xde00 || re.lastIndex !== 4) throw 2;
    export const result = [m.index, m[1].length, re.lastIndex];
  `,
    { result: [3, 1, 4] }
  );
});

test("a non-writable lastIndex throws on both a match and a reset to the existing zero", () => {
  for (const input of ["hit", "miss"]) {
    check(
      "/h/g",
      `
      Object.defineProperty(re, "lastIndex", { writable: false });
      re.exec("${input}");
    `,
      {},
      { error: "TypeError", cause: "engine_error" }
    );
  }
});

test("exec checks the receiver before reading lastIndex and respects a replaced method", () => {
  check(
    "/a/",
    `
    let read = false;
    let caught = false;
    const fake = { exec: re.exec, get lastIndex() { read = true; return 0; } };
    try { fake.exec("a"); } catch { caught = true; }
    if (read || !caught) throw 1;
    export { read, caught };
  `,
    { read: false, caught: true }
  );
  check(
    "/a/",
    `
    re.exec = () => "overridden";
    export const value = re.exec("a");
    if (value !== "overridden") throw 1;
  `,
    { value: "overridden" }
  );
});

test("unsupported patterns, flags and observable conversions stop before publication", () => {
  check(
    String.raw`/(a)\1/g`,
    'export const value = re.exec("aa")[0];',
    { value: "aa" },
    { refusal: /unsupported RegExp exec pattern/ }
  );
  check("/x/i", 'export const value = re.exec("X")[0];', { value: "X" }, { refusal: /unsupported RegExp exec flag/ });
  check(
    "/a/",
    're.lastIndex = { valueOf() { throw new RangeError(); } }; re.exec("a");',
    {},
    { error: "RangeError", refusal: /RegExp exec needs numeric lastIndex/ }
  );
  check(
    "/a/",
    "re.exec({ toString() { throw new RangeError(); } });",
    {},
    { error: "RangeError", refusal: /unimplemented host function %RegExp\.prototype\.exec%/ }
  );
});

test("an inherited result setter cannot substitute for an own data property", () => {
  check(
    "/a/",
    `
    Object.defineProperty(Array.prototype, "index", { configurable: true, set() { throw 1; } });
    const m = re.exec("ba");
    delete Array.prototype.index;
    export const index = m.index;
  `,
    { index: 1 },
    { refusal: /inherited RegExp result field/ }
  );
});

test("anchored test accepts a lazy wildcard but declines greedy dot and lazy class repeats", () => {
  const body = String.raw`
    export const result = [re.test("ab()"), re.test("a()"), re.test("a\nb()")];
    if (!result[0] || !result[1] || result[2]) throw 1;
  `;
  const expected = { result: [true, true, false] };
  check(String.raw`/^a[a-z]*\(\)$/`, body, expected);
  check(String.raw`/^a.*?\(\)$/`, body, expected);
  for (const pattern of [String.raw`/^a[a-z]*?\(\)$/`, String.raw`/^a.*\(\)$/`]) {
    check(pattern, body, expected, { refusal: /unsupported regular expression or input to RegExp\.test/ });
  }
});

// Ask Node for the answers independently, then require both CoreJS startup
// runs to check each one before observing the emitted graph again in Node.
function compareTest(re, inputs) {
  const result = inputs.map((input) => re.test(input));
  const calls = inputs.map((input) => `re.test(${sourceString(input)})`);
  const checks = result.map((answer, i) => `if (result[${i}] !== ${answer}) throw ${i};`);
  check(
    re.toString(),
    `export const result = [${calls.join(", ")}];
     ${checks.join("\n")}
     if (re.lastIndex !== 0) throw -1;`,
    { result }
  );
}

test("anchored literals cannot overlap and dot excludes all four UTF-16 line terminators", () => {
  compareTest(/^ab.*?bc$/, ["", "abc", "abbc", "abbc-bc", "zabbc", "abbcz", "abbc\n", "abBc"]);
  compareTest(
    /^a\..*?\[b\]\{c\}\$$/,
    ["", "😀", "\ud800", "\udfff", "\t", "\u0085", "\n", "\r", "\u2028", "\u2029"].map((mid) => `a.${mid}[b]{c}$`)
  );
});

test("global test and exec share lastIndex and pattern support", () => {
  check(
    "/a+/g",
    `const first = re.test("aba");
     const index = re.lastIndex;
     const second = re.exec("aba");
     const miss = re.test("aba");
     export const result = [first, index, second.index, miss, re.lastIndex];
     if (!first || index !== 1 || second.index !== 2 || miss || re.lastIndex !== 0) throw "wrong cursor";`,
    { result: [true, 1, 2, false, 0] }
  );
  for (const call of ["test", "exec"]) {
    check(
      "/^a.*?b/g",
      `export const result = !!re.${call}("axb");`,
      { result: true },
      { refusal: /unsupported RegExp exec pattern/ }
    );
  }
});

test("the Boolean fragment declines unsupported syntax, flags and over-budget matches", () => {
  const refusal = /unsupported regular expression or input to RegExp\.test/;
  for (const pattern of [
    /^a.+?b$/,
    /^a.*?x.*?b$/,
    /^a.*?(b)$/,
    /^.*?b$/,
    /^a.*?$/,
    /a.*?b$/,
    /^a.*?b/,
    /^a.*?b/i,
    /^a.*?b/s,
  ]) {
    check(pattern.toString(), 'export const result = re.test("axb");', { result: true }, { refusal });
  }
  check(
    "/^a.*?b$/",
    'export const value = re.exec("ab")[0];',
    { value: "ab" },
    { refusal: /unsupported RegExp exec pattern/ }
  );
  // Exactly 256 source characters and 1024 UTF-16 units, then one extra of each.
  const head = "a".repeat(250);
  const input = head + "😀".repeat(386) + "xb";
  compareTest(new RegExp(`^${head}.*?b$`), [input]);
  for (const [pattern, text] of [
    [`/^${head}x.*?b$/`, head + "xb"],
    ["/^a.*?b$/", "a" + input],
  ]) {
    check(pattern, `export const result = re.test("${text}");`, { result: true }, { refusal });
  }
});

test("test still requires zero lastIndex and the original exec for a supported wildcard", () => {
  check(
    "/^a.*?b$/",
    're.lastIndex = 1; export const result = [re.test("ab"), re.lastIndex];',
    { result: [true, 1] },
    { refusal: /RegExp\.test with a nonzero lastIndex/ }
  );
  check(
    "/^a.*?b$/",
    `
      let calls = 0;
      re.exec = () => { calls++; return null; };
      export const result = [re.test("ab"), calls];
    `,
    { result: [false, 1] },
    { refusal: /RegExp\.test with a replaced exec/ }
  );
});

// Reading the getter before checking the brand would suppress the
// TypeError and incorrectly certify normal startup.
for (const call of ['fake.test("ab")', '"ab".match(fake)']) {
  test("unbranded receiver skips lastIndex in " + call, () => {
    check(
      "/^a.*?b$/",
      `
      let reads = 0;
      const fake = {
        test: re.test, exec: re.exec, global: false, [Symbol.match]: re[Symbol.match],
        get lastIndex() { reads++; return 0; }
      };
      try { ${call}; } catch (error) { if (reads === 0) throw error; }
    `,
      {},
      { error: "TypeError", cause: "engine_error" }
    );
  });
}

test("a moved global replacement leaves the overlapping delimiter for the next alternative", () => {
  check(
    "/(x).*?(?=aba)|aba/g",
    `
    export const value = "x😀ababa".replace(re, "<$1|$&>");
    if (value !== "<x|x😀><|aba>ba" || re.lastIndex !== 0) throw 1;
  `,
    { value: "<x|x😀><|aba>ba" }
  );
});

test("a captured start is tried before a negated class, only at offset zero", () => {
  check(
    "/(^|[^x])b/g",
    `
    const strip = "box".replace(re, "$1");
    const tags = "bbbbxbab".replace(re, "<$1:$&:$$>");
    if (strip !== "ox" || tags !== "<:b:$><b:bb:$>bxb<a:ab:$>" || re.lastIndex !== 0) throw 1;
    export const result = [strip, tags];
  `,
    { result: ["ox", "<:b:$><b:bb:$>bxb<a:ab:$>"] }
  );
});

test("the prefix captures a single original UTF-16 unit before the literal", () => {
  for (const [pattern, text] of [
    [/(^|[^\\])\^/g, "^q^\\^"],
    [/(^|[^x\-y])ab/g, "zabxab-ababyab"],
    [/(^|[^x])b/g, "😀b\nb"],
  ]) {
    const expected = text.replace(pattern, "[$1]");
    check(
      pattern.toString(),
      `export const value = ${sourceString(text)}.replace(re, "[$1]");
       if (value !== ${sourceString(expected)}) throw 1;`,
      { value: expected }
    );
  }
});

test("unsupported prefix syntax, flags, templates and dirty instances still stop", () => {
  for (const [pattern, replacement, setup = ""] of [
    [/(^|[^a-z])b/g, "$1"],
    [/(^|[^x])b+/g, "$1"],
    [/(^|[^x])/g, "$1"],
    [/(^|[^x])b/gm, "$1"],
    [/(^|[^x])b/g, "$10"],
    [/(^|[^x])b/g, "$1", "re.lastIndex = 1;"],
  ]) {
    check(
      pattern.toString(),
      `${setup} export const value = "miss".replace(re, "${replacement}");`,
      { value: "miss" },
      { refusal: /unimplemented host function %String\.prototype\.replace%/ }
    );
  }
});

test("a prefix scan counts its input bound in UTF-16 units even on a miss", () => {
  const limit = "😀".repeat(2048);
  for (const text of [limit, limit + "x"]) {
    check(
      "/(^|[^x])b/g",
      `export const value = ${sourceString(text)}.replace(re, "$1");`,
      { value: text },
      text === limit ? {} : { refusal: /unimplemented host function %String\.prototype\.replace%/ }
    );
  }
});
