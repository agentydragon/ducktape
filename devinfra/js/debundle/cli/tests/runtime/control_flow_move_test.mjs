import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";
import { binding, sourceMatch, specArgs, stageSpec } from "./selector_spec.mjs";

// Top-level control flow moves as one unit, in source order with its neighbours.
function split(source, selectors, { ownerImports = [], flags = [] } = {}) {
  const spec = stageSpec(source, selectors, { owner: "worker", ownerImports });
  const { entry, out } = spec;
  const run = runDebundle(specArgs(spec, flags));
  return { entry, out, run };
}

// Each case observes through the exported `seen`, so certified startup runs to
// the end of the module unless the reference world stops at `stop`.
for (const [kind, source, selectors, stop] of [
  [
    "an effectful `if` with its neighbours",
    'const seen = []; const a = 1; seen.push("before"); if (a) { seen.push("if"); } seen.push("after"); export { a, seen };',
    [
      binding("seen"),
      binding("a"),
      sourceMatch('seen.push("before");'),
      sourceMatch('if (a) { seen.push("if"); }'),
      sourceMatch('seen.push("after");'),
    ],
  ],
  [
    "an `if` whose hoisted `var` the entry imports back",
    "const seen = []; const base = 3; if (base) { var counter = base * 2; } seen.push(counter); export { counter, seen };",
    [binding("seen"), binding("base"), sourceMatch("if (base) { var counter = base * 2; }", ["counter"])],
  ],
  [
    "a labeled block left by `break`",
    "const seen = []; let n = 0; done: { n++; if (n) break done; n = 9; } seen.push(n); export { n, seen };",
    [binding("seen"), binding("n"), sourceMatch("done: { n++; if (n) break done; n = 9; }")],
  ],
  [
    "a `switch`",
    'const seen = []; const a = 2; switch (a) { case 2: seen.push("two"); } export { a, seen };',
    [binding("seen"), binding("a"), sourceMatch('switch (a) { case 2: seen.push("two"); }')],
  ],
  [
    "a labeled loop",
    "const seen = []; const a = 2; out: for (let i = 0; i < 3; i++) { if (i == a) break out; seen.push(i); } export { a, seen };",
    [
      binding("seen"),
      binding("a"),
      sourceMatch("out: for (let i = 0; i < 3; i++) { if (i == a) break out; seen.push(i); }"),
    ],
  ],
  [
    "a `try`",
    'const seen = []; const a = 1; try { seen.push(a); } finally { seen.push("f"); } export { a, seen };',
    [binding("seen"), binding("a"), sourceMatch('try { seen.push(a); } finally { seen.push("f"); }')],
  ],
  // The reference run treats these loops and the block-scoped function as opaque code.
  [
    "loops",
    "const seen = []; const a = 1; while (false) {} for (const x of [a]) seen.push(x); export { a, seen };",
    [binding("seen"), binding("a"), sourceMatch("while (false) {}"), sourceMatch("for (const x of [a]) seen.push(x);")],
    "opaque code",
  ],
  [
    "a block declaring a block-scoped function",
    "const seen = []; const a = 1; { function f() { return a; } seen.push(f()); } export { a, seen };",
    [binding("seen"), binding("a"), sourceMatch("{ function f() { return a; } seen.push(f()); }")],
    "opaque code",
  ],
]) {
  test(`move ${kind}`, () => {
    const { entry, out, run } = split(source, selectors, { flags: stop ? ["--placement-only"] : [] });
    assert.equal(run.status, 0, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/worker.mjs"]);
    assert.equal(verdict.guarantee, "all_outcomes");
    if (stop) assert.equal(verdict.reference.reason, stop);
    else assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

test("the entry imports a `var` hoisted out of a moved `if`", () => {
  const { out, run } = split("const base = 3; if (base) { var counter = base * 2; } export { counter };", [
    binding("base"),
    sourceMatch("if (base) { var counter = base * 2; }", ["counter"]),
  ]);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import \{counter\} from "\.\/main\/worker\.mjs"/);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")).exports, { counter: 6 });
});

for (const [name, source, selectors, ownerImports] of [
  [
    "an effectful `if` moved ahead of an earlier effect",
    'const a = 1; console.log("before"); if (a) { console.log("if"); } console.log("after"); export { a };',
    [sourceMatch('if (a) { console.log("if"); }')],
    [{ chunk: "main" }],
  ],
  [
    "a `switch` moved ahead of an earlier effect",
    'console.log("before"); switch (1) { case 1: console.log("switch"); } export const k = 1;',
    [sourceMatch('switch (1) { case 1: console.log("switch"); }')],
    [],
  ],
]) {
  test("refuse " + name, () => {
    const { out, run } = split(source, selectors, { ownerImports });
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.ok(JSON.parse(run.stdout).refusal.scheduleFailure, JSON.parse(run.stdout).reason);
    assert.equal(existsSync(out), false);
  });
}
