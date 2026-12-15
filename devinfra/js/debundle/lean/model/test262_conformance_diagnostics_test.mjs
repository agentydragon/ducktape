import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { assertCoreJSResult, harness, runJsonTool } from "./test262_conformance.mjs";

const file = "selected-case.js";

const normal = {
  end: "normal",
  world: "",
  detail: "",
  order: ["main"],
  out: [],
  region: 0,
  left: 0,
  hostLeft: 0,
  handed: 0,
  pendingJobs: 0,
};
assert.doesNotThrow(() => assertCoreJSResult(file, normal));
for (const [end, detail, category] of [
  ["fuel", "", "execution budget"],
  ["violated", "binding changed", "violated premise"],
]) {
  const result = { ...normal, end, detail, pendingJobs: null };
  assert.throws(() => assertCoreJSResult(file, result), { category });
}
assert.throws(
  () =>
    assertCoreJSResult(file, { ...normal, end: "malformed", detail: "unsupported AST", order: [], pendingJobs: null }),
  /unsupported: CoreJS rejected the AST/
);
assert.throws(
  () => assertCoreJSResult(file, { ...normal, end: "unknown", detail: "model: unsupported Proxy method" }),
  /selected-case\.js: unsupported: CoreJS stopped: model: unsupported Proxy method/
);
assert.throws(
  () => assertCoreJSResult(file, { ...normal, world: "fetch" }),
  /selected-case\.js: unsupported: CoreJS made an unrecorded host call: fetch/
);
assert.throws(
  () => assertCoreJSResult(file, { ...normal, end: "throw", detail: "Test262 assertion failed" }),
  /selected-case\.js: genuine mismatch: Node controls passed, but CoreJS ended throw: Test262 assertion failed/
);
for (const result of [
  null,
  {},
  { ...normal, end: "unexpected" },
  { ...normal, world: null },
  { ...normal, pendingJobs: 1 },
  { ...normal, end: "fuel" },
  { ...normal, region: -1 },
  { ...normal, left: 1 },
  { ...normal, out: [42] },
]) {
  assert.throws(() => assertCoreJSResult(file, result), { category: "harness error" });
}

// Compare the subset shim to the pinned Test262 harness in independent realms.
const reference = process.argv
  .slice(2)
  .map((file) => readFileSync(file, "utf8"))
  .join("\n");
for (const setup of [reference, harness]) {
  const check = (source) => vm.runInNewContext(setup + "\n" + source);
  check("assert(true); assert.throws(TypeError, () => { throw new TypeError(); });");
  for (const bad of [
    "assert(1);",
    "assert.throws(Error, () => { throw new TypeError(); });",
    "assert.throws(TypeError, null);",
    "assert.throws(Error, () => {});",
  ])
    assert.throws(() => check(bad), bad);
}

// Only a parser rejection is a feature boundary. Other failures are broken controls.
const parse = (args, executable = process.env.TEST262_NATIVE_JS) =>
  runJsonTool(file, "Lean parser", executable, args, { parser: true });
const input = path.join(process.env.TEST_TMPDIR, "invalid.js");
assert.throws(() => parse(["parse", input]), /harness error/);
writeFileSync(input, "const x = ;");
assert.throws(() => parse(["parse", input]), /unsupported: Lean parser rejected/);
assert.throws(() => parse([]), /harness error/);
for (const script of [
  "process.exit(1)",
  "process.exit(70)",
  "process.kill(process.pid, 'SIGTERM')",
  "console.log('not JSON')",
  "console.log('{}')",
])
  assert.throws(() => parse(["-e", script], process.execPath), /harness error/);

// Exercise the suite entry point, Node controls, parser and CoreJS on independent scripts.
// Keep these deliberately failing runs out of the pinned archive reports.
function failedSuite(suite, sources, diagnostic) {
  const root = path.join(process.env.TEST_TMPDIR, suite);
  mkdirSync(path.join(root, "test"), { recursive: true });
  const cases = sources.map((source, index) => {
    const id = `test/${index}.js`;
    if (source !== null) writeFileSync(path.join(root, id), source);
    return { suite, id, expect: "pass" };
  });
  const manifest = path.join(root, "manifest.json");
  writeFileSync(manifest, JSON.stringify(cases));
  const child = spawnSync(
    process.execPath,
    [path.join(import.meta.dirname, "test262_suite.mjs"), ...cases.map(({ id }) => path.join(root, id))],
    {
      encoding: "utf8",
      env: {
        ...process.env,
        TEST262_SUITE: suite,
        TEST262_STA: path.join(root, "harness", "sta.js"),
        TEST262_MANIFEST: manifest,
        TEST_UNDECLARED_OUTPUTS_DIR: root,
      },
    }
  );
  assert.equal(child.status, 1, child.stderr);
  assert.match(child.stderr, diagnostic);
  return readFileSync(path.join(root, "test262.jsonl"), "utf8")
    .trim()
    .split("\n")
    .map((line) => JSON.parse(line))
    .map(({ id, outcome, result }) => [id, outcome, result?.end]);
}

const pass = 'assert.sameValue("A".codePointAt(), 65);';
assert.deepEqual(
  failedSuite(
    "collect",
    [pass, "Math.random();", "let i = 0; while (i < 100001) i++;", pass],
    /2 Test262 cases failed/
  ),
  [
    ["test/0.js", "pass", "normal"],
    ["test/1.js", "unsupported", "unknown"],
    ["test/2.js", "execution budget", "fuel"],
    ["test/3.js", "pass", "normal"],
  ]
);
assert.deepEqual(
  failedSuite(
    "reference",
    [pass, "undeclared = 1;", pass],
    /harness error: Node strict reference control failed: ReferenceError/
  ),
  [
    ["test/0.js", "pass", "normal"],
    ["test/1.js", "harness error", undefined],
    ["test/2.js", "pass", "normal"],
  ]
);
assert.deepEqual(failedSuite("abort", [pass, null, pass], /harness error: read Test262 source/), [
  ["test/0.js", "pass", "normal"],
  ["test/1.js", "harness error", undefined],
]);
