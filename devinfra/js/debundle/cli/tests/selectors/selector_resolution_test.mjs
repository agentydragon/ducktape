import assert from "node:assert/strict";
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runDebundle } from "../../check_move.mjs";

const pins = [
  ["left", "a", "first"],
  ["right", "b", "second"],
];

const modulesOf = (...names) => names.map((module) => ({ module }));
const dep = { chunk: "dep" };
const bindDep = ["--chunk", "dep=dep.mjs"];

function pin([owner, name, alias], imports = []) {
  return [
    owner,
    `imports: ${JSON.stringify(imports)}
members:
  - name: ${alias}
    selector: {binding: {name: ${name}, kind: variable_declarator}}
`,
  ];
}

function run(label, source, chunkImports, members = pins, flags = []) {
  return runSpec(
    label,
    source,
    members.map((member) => pin(member)),
    flags,
    { chunkImports }
  );
}

async function runSpec(
  label,
  source,
  members,
  flags,
  { options = [], mode = { kind: "inline_in_entry" }, order = members.map(([owner]) => owner), chunkImports }
) {
  assert.ok(Array.isArray(chunkImports));
  const root = path.join(process.env.TEST_TMPDIR, label);
  const modules = path.join(root, "modules");
  const config = path.join(root, "config.yaml");
  const entry = path.join(root, "main.mjs");
  const out = path.join(root, "out");
  mkdirSync(path.join(modules, "library"), { recursive: true });
  writeFileSync(entry, source);
  writeFileSync(path.join(root, "js-files.txt"), "main.mjs\n");
  writeFileSync(
    config,
    `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
chunks:
  main:
    module_roots: [library]
    unassigned_mode: ${JSON.stringify(mode)}
    import_order: ${JSON.stringify(order)}
    imports: ${JSON.stringify(chunkImports)}
`
  );
  for (const [owner, spec] of members) {
    const file = path.join(modules, "library", owner + ".yaml");
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(file, spec);
  }
  // Every control, including the rejected inputs, is a runnable ES module.
  const original = await import(pathToFileURL(entry));
  assert.deepEqual({ ...original }, { result: 14 });
  rmSync(out, { recursive: true, force: true });
  const args = ["--renames=on", "--spec-config", config, "--modules-root", modules, "--chunk", "main=main.mjs"];
  const result = runDebundle([...flags, ...args, ...options, entry, out]);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.mode, "certified_startup");
  return { entry, out, status: result.status, verdict };
}

const structural = `source_matches:
  - match: 'const first = 5;'
    bindings: [first]
`;

test("pin a public alias to its local declaration and require every export", async () => {
  const source = "const x = 14; const result = 5; export { x as result };";
  const spec = `imports: []
members:
  - name: answer
    selector: {export: result}
`;
  const accepted = await runSpec("export-pin", source, [["part", spec]], [], { chunkImports: modulesOf("part") });
  assert.equal(accepted.status, 0, JSON.stringify(accepted.verdict));
  assert.deepEqual(accepted.verdict.moves[0].members, { 0: { x: "answer" } });
  assert.equal((await import(pathToFileURL(path.join(accepted.out, "main.mjs")))).result, 14);

  const missing = spec + "  - selector: {export: x}\n";
  const refused = await runSpec("missing-export", source, [["part", missing]], [], {
    chunkImports: modulesOf("part"),
  });
  assert.equal(refused.status, 1);
  assert.match(refused.verdict.reason, /missing public export "x"/);
  assert.equal(existsSync(refused.out), false);
});

test("pin the declaration that uses an import, not the imported binding", async () => {
  const source = 'import { helper as h } from "./dep.mjs"; const result = h; export { result };';
  const attempt = (label, binding) => {
    const root = path.join(process.env.TEST_TMPDIR, label);
    mkdirSync(root);
    writeFileSync(path.join(root, "dep.mjs"), "export const helper = 14;");
    const spec = `imports: [{chunk: dep}]
members: [{selector: {binding: {${binding}}}}]\n`;
    return runSpec(label, source, [["part", spec]], ["--lower-all"], {
      options: bindDep,
      chunkImports: [dep, ...modulesOf("part")],
    });
  };
  const refused = await attempt("import-pin", "name: h, kind: import_specifier");
  assert.equal(refused.status, 1);
  assert.match(refused.verdict.reason, /cannot move import binding `h`; select the declaration that uses it/);
  assert.equal(existsSync(refused.out), false);

  const accepted = await attempt("import-user", "name: result");
  assert.equal(accepted.status, 0, JSON.stringify(accepted.verdict));
  assert.deepEqual(accepted.verdict.moves[0].units, [1]);
  assert.equal((await import(pathToFileURL(path.join(accepted.out, "main.mjs")))).result, 14);
});

test("a chunk request can name a later owner in a batch", async () => {
  const source = "const a = 5; const b = a + 4; export const result = a + b;";
  const members = [pin(pins[0]), pin(pins[1], modulesOf("left"))];
  const chunkImports = modulesOf("left", "right");
  const batch = await runSpec("later-batch", source, members, [], { chunkImports });
  assert.equal(batch.status, 0, JSON.stringify(batch.verdict));
  assert.equal(batch.verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal((await import(path.join(batch.out, "main.mjs"))).result, 14);

  const empty = await runSpec("empty-step", source, members, [], {
    chunkImports: [],
  });
  rejected(empty, /operation 1: main\.mjs: imports: missing main\/left\.mjs/);
});

test("a module with no claims cannot import a moved owner", async () => {
  const source = "const a = 5; const b = 9; export const result = a + b;";
  const [owner, left] = pin(pins[0]);
  const attempt = (label, spec) =>
    runSpec(
      label,
      source,
      [
        [owner, left],
        ["Empty", spec],
      ],
      [],
      {
        chunkImports: [{ module: "left" }],
      }
    );
  const refused = await attempt("empty-importer", "imports: [{module: left}]\n");
  assert.equal(refused.status, 1);
  assert.match(refused.verdict.reason, /main::empty: cannot apply imports to a module with no claimed units/);
  assert.equal(existsSync(refused.out), false);

  const orphan = await attempt("orphan-comment", "imports: []\ncomment: No destination\n");
  assert.equal(orphan.status, 1);
  assert.match(orphan.verdict.reason, /module comment has no emitted owner/);
  assert.equal(existsSync(orphan.out), false);

  const accepted = await attempt("empty-owner", "members: []\nimports: []\n");
  assert.equal(accepted.status, 0, JSON.stringify(accepted.verdict));
  const [decision] = accepted.verdict.layoutDecisions.chunks;
  assert.equal(decision.modules.find(({ owner }) => owner === "empty").emitted, false);
  assert.deepEqual(
    accepted.verdict.moves.map(({ owner }) => owner),
    ["left"]
  );
  assert.equal(existsSync(path.join(accepted.out, "main", "empty.mjs")), false);
  assert.equal((await import(pathToFileURL(path.join(accepted.out, "main.mjs")))).result, 14);
});

test("a bad request prevents publishing even an independent sibling", async () => {
  const source = "const a = 5; const b = 9; export const result = a + b;";
  const attempt = (name, imports) =>
    runSpec(name, source, [["left", structural + "imports: " + imports + "\n"], pin(pins[1])], [], {
      chunkImports: modulesOf("left", "right"),
    });
  rejected(await attempt("missing-sibling", "[{module: missing}]"), /missing/);
  const { out, status, verdict } = await attempt("both", "[]");
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(
    verdict.moves.map(({ owner, units }) => [owner, units]),
    [
      ["left", [0]],
      ["right", [1]],
    ]
  );
  assert.deepEqual({ ...(await import(path.join(out, "main.mjs"))) }, { result: 14 });
});

for (const [label, declarations, ordinals] of [
  ["ordered", "a = 7, b = 7", [0, 1]],
  ["reordered", "b = 7, a = 7", [1, 0]],
]) {
  test(`direct aliases follow split declarators: ${label}`, async () => {
    const { out, status, verdict } = await run(
      label,
      `const ${declarations}; export const result = a + b;`,
      modulesOf("left", "right")
    );
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.status, "accepted");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal(verdict.moves.length, 2);
    for (const [i, [owner, name, alias]] of pins.entries()) {
      const move = verdict.moves[i];
      assert.equal(move.owner, owner);
      assert.equal(move.target, `main/${owner}.mjs`);
      assert.deepEqual(move.units, [ordinals[i]]);
      assert.deepEqual(move.members, { [ordinals[i]]: { [name]: alias } });
      const provider = await import(pathToFileURL(path.join(out, move.target)));
      assert.deepEqual({ ...provider }, { [alias]: 7 });
    }
    const emitted = await import(pathToFileURL(path.join(out, "main.mjs")));
    assert.deepEqual({ ...emitted }, { result: 14 });
  });
}

function rejected({ out, status, verdict }, reason) {
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, reason);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
}

test("import_order rejects two spellings of the same selected owner", async () => {
  const source = "const a = 5; export const result = a + 9;";
  const result = await runSpec("case-collision", source, [["Left", structural + "imports: []\n"]], [], {
    chunkImports: modulesOf("left"),
    order: ["LEFT", "left"],
  });
  rejected(result, /import_order: duplicate module in resolved placement/);
});

test("a catchall supplies the reader's private bindings without moving import or export lists", async () => {
  const total = ["reader", "result", "total"];
  const reader = pin(total, modulesOf("rest"));
  const attempt = (label, members, chunkImports, mode, order) => {
    const root = path.join(process.env.TEST_TMPDIR, label);
    mkdirSync(root);
    writeFileSync(path.join(root, "dep.mjs"), "export const n = 9;");
    const source = 'import {n} from "./dep.mjs"; const a=5,b=n; const result=a+b; export {result};';
    return runSpec(label, source, members, ["--lower-all"], {
      options: bindDep,
      mode,
      order,
      chunkImports,
    });
  };
  const mode = { kind: "catchall_file", target: "/Rest/" };
  rejected(
    await attempt("inline-reader", [pin(total, [{ chunk: "main" }])], [dep, ...modulesOf("reader")]),
    /unclaimed/
  );
  const viaRest = [dep, ...modulesOf("rest", "reader")];
  rejected(await attempt("unordered-rest", [reader], viaRest, mode), /rest.*absent from the authored import order/);
  for (const existing of [false, true]) {
    const members = [existing ? pin(["rest", "a", "first"], [dep]) : ["rest", "imports: [{chunk: dep}]\n"], reader];
    const { out, status, verdict } = await attempt("facade-" + existing, members, viaRest, mode, ["rest", "reader"]);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(
      verdict.moves.map(({ owner, units }) => [owner, units]),
      [
        ["rest", [1, 2]],
        ["reader", [3]],
      ]
    );
    assert.deepEqual(verdict.moves[0].members, existing ? { 1: { a: "first" } } : {});
    assert.deepEqual({ ...(await import(path.join(out, "main.mjs"))) }, { result: 14 });
  }
});

test("an unused catchall with an empty request row needs no file", async () => {
  const { status, verdict } = await runSpec(
    "unused-catchall",
    "const a=5; const b=14; export {b as result};",
    [["left", structural + "imports: []\n"], pin(pins[1]), ["rest", "imports: []\n"]],
    [],
    { mode: { kind: "catchall_file", target: "rest" }, chunkImports: modulesOf("left", "right") }
  );
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(
    verdict.moves.map((move) => move.owner),
    ["left", "right"]
  );
});

test("the default catchall only receives unclaimed declarations", async () => {
  for (const claimed of [true, false]) {
    const members = claimed ? [["left", structural + "imports: []\n"]] : [];
    members.push(["residual/unhandled", "imports: []\n"]);
    const { status, verdict } = await runSpec(
      "default-" + claimed,
      "const a=5; const b=14; export {b as result};",
      members,
      [],
      {
        mode: { kind: "catchall_file" },
        chunkImports: modulesOf(...members.map(([owner]) => owner)),
      }
    );
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.deepEqual(verdict.moves.at(-1).units, claimed ? [1] : [0, 1]);
  }
});

test("a binding window skips inserted statements and selects the same functions as a use-site pin", async () => {
  const first = "function first(ANYTHING, ANYTHING) { STMT_LIST; }";
  const second = "function second(value) { return first(ARGS) + 6; }";
  for (const [tag, between, index] of [
    ["adjacent", "", 1],
    ["inserted", "const u = 7; const v = 8;", 3],
  ]) {
    const source = `function a(x, y) { return x + 5; } ${between}
      function b(z) { return a(z, 1) + 6; } export const result = b(3);`;
    const attempt = (label, pattern) => {
      const spec = `imports: []
source_matches:
  - match: '${pattern}'
    bindings: [first, second]
`;
      return runSpec(`binding-window-${tag}-${label}`, source, [["pair", spec]], [], {
        chunkImports: modulesOf("pair"),
      });
    };
    for (const [label, pattern] of [
      ["gap", `${first} STMT_LIST; ${second}`],
      ["use", second],
    ]) {
      const { status, verdict, out } = await attempt(label, pattern);
      assert.equal(status, 0, verdict.reason);
      assert.deepEqual(verdict.moves[0].units, [0, index]);
      assert.deepEqual(verdict.moves[0].members, { 0: { a: "first" }, [index]: { b: "second" } });
      assert.equal((await import(pathToFileURL(path.join(out, "main.mjs")))).result, 14);
    }
    if (between) rejected(await attempt("no-gap", `${first} ${second}`), /noMatch/);
  }
});

test("an anonymous claim selects only the last statement across a gap", async () => {
  const setup = "const a = 14;";
  const effect = "if (true) { void 3; void 4; }";
  const gap = `${setup} STMT_LIST_between; ${effect}`;
  const claim = (pattern) => `imports: []
source_matches:
  - match: '${pattern}'
    claim_statement: true
`;
  for (const [tag, between, result] of [
    ["adjacent", "", "a"],
    ["inserted", "let n = 13; n += 1;", "n"],
  ]) {
    const source = `${setup} ${between} ${effect} export { ${result} as result };`;
    // The catchall keeps the intervening assignment in source order and
    // receives exactly the units left unclaimed by the two selectors.
    const rest = between ? [["rest", "imports: []\n"]] : [];
    const attempt = (label, pattern, extra = []) => {
      const members = [pin(pins[0]), ...rest, ["effect", claim(pattern)], ...extra];
      return runSpec(`claim-window-${tag}-${label}`, source, members, [], {
        mode: between ? { kind: "catchall_file", target: "rest" } : undefined,
        chunkImports: modulesOf(...members.map(([owner]) => owner)),
      });
    };
    const accepted = async (label, pattern) => {
      const { status, verdict, out } = await attempt(label, pattern);
      assert.equal(status, 0, verdict.reason);
      assert.deepEqual(
        verdict.moves.map(({ owner, units }) => [owner, units]),
        [["left", [0]], ...(between ? [["rest", [1, 2]]] : []), ["effect", [between ? 3 : 1]]]
      );
      assert.equal((await import(pathToFileURL(path.join(out, "main.mjs")))).result, 14);
    };
    await accepted("gap", gap);
    await accepted("context-gap", `${setup} STMT_LIST; ${effect}`);
    if (!between) {
      await accepted("adjacent", `${setup} ${effect}`);
      await accepted("nested", "if (true) { STMT_LIST_setup; void 4; }");
      continue;
    }
    await accepted("leading", `STMT_LIST; ${effect}`);
    rejected(await attempt("no-gap", `${setup} ${effect}`), /noMatch/);
    await accepted("alpha-renamed-context", `const b = 14; STMT_LIST; ${effect}`);
    rejected(await attempt("wrong-literal", `const b = 15; STMT_LIST; ${effect}`), /noMatch/);
    const collision = await attempt("collision", gap, [["other", claim(effect)]]);
    rejected(collision, /shares a resolved source unit/);
    assert.equal(collision.verdict.selectorFailure.counts.unsatisfiable, 2);
    const capture = collision.verdict.selectorFailure.first_conflicting_capture;
    assert.deepEqual(capture.owners, ["effect", "other"]);
    assert.deepEqual(capture.entity, { anonymous_statement: 0 });
    assert.equal(source.slice(capture.source_span.start, capture.source_span.end), effect);
    const invalid = /claim_statement requires a fixed final statement/;
    rejected(await attempt("trailing", `${effect} STMT_LIST;`), invalid);
    rejected(await attempt("deferred", "void AST_CONTAINS_BINDING(missing); STMT_LIST;"), invalid);
  }
});

test("anonymous claims require a whole statement after matching the source", async () => {
  const packed = "const a=5; const b=9,c=()=>a; ";
  const result = "export const result=b+c(5);";
  const pattern = "const n=9,read=AST_CONTAINS_BINDING(first);";
  const claim = (match) => `source_matches:
  - match: '${match}'
    claim_statement: true
`;
  const first = pin(pins[0]);
  const invalid = /claim_statement requires one anonymous statement/;

  // The guard sees c, already pinned by this owner. It cannot claim b by
  // projecting the enclosing declaration onto the first split unit.
  const [, last] = pin(["pair", "c", "last"], modulesOf("left"));
  for (const [label, match] of [
    ["packed", pattern],
    ["hole", "const base=5; STMT;"],
  ]) {
    rejected(
      await runSpec("anonymous-" + label, packed + result, [first, ["pair", last + claim(match)]], [], {
        chunkImports: modulesOf("left", "pair"),
      }),
      invalid
    );
  }
  rejected(
    await runSpec(
      "anonymous-single",
      "const b=14; export {b as result};",
      [["only", "imports: []\n" + claim("const n=14;")]],
      [],
      { chunkImports: modulesOf("only") }
    ),
    invalid
  );

  // Both declarators may be owned by name and serve as context for an
  // anonymous statement in another module. Only a real capture satisfies it.
  const [, middle] = pin(["pair", "b", "middle"], modulesOf("left"));
  const pair =
    middle +
    `source_matches:
  - match: '${pattern}'
    bindings: [read]
`;
  const owners = (anchor) => [
    first,
    ["pair", pair],
    ["effect", "imports: [{module: left}]\n" + claim(pattern + ` void AST_CONTAINS_BINDING(${anchor});`)],
  ];
  const source = (callback) => packed + `void (${callback}); ` + result;
  const attempt = (label, callback, anchor = "first") =>
    runSpec(label, source(callback), owners(anchor), [], {
      chunkImports: modulesOf("left", "pair", "effect"),
    });
  const shadow = await attempt("anonymous-shadow", "a=>a");
  rejected(shadow, /anonymous_statement.*noMatch/);
  const failure = shadow.verdict.selectorFailure;
  assert.deepEqual(failure.counts, { no_match: 1 });
  assert.equal(failure.first_conflicting_capture, undefined);
  const hint = failure.first_mismatch;
  assert.equal(hint.logical_module, "effect");
  assert.equal(hint.template_index, 1);
  assert.equal(hint.body_index, 2);
  assert.equal(source("a=>a").slice(hint.source_span.start, hint.source_span.end), "void (a=>a);");
  const unresolved = await attempt("anonymous-unresolved", "()=>a", "missing");
  rejected(unresolved, /missing/);
  assert.equal(unresolved.verdict.selectorFailure.counts.invalid, 1);
  assert.equal(unresolved.verdict.selectorFailure.first_mismatch, undefined);
  const { status, verdict, out } = await attempt("anonymous-capture", "()=>a");
  assert.equal(status, 0, verdict.reason);
  assert.equal(verdict.selectorFailure, undefined);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(
    verdict.moves.map(({ owner, units, members }) => [owner, units, members]),
    [
      ["left", [0], { 0: { a: "first" } }],
      ["pair", [1, 2], { 1: { b: "middle" }, 2: { c: "read" } }],
      ["effect", [3], {}],
    ]
  );
  assert.deepEqual({ ...(await import(path.join(out, "main.mjs"))) }, { result: 14 });
});

test("a binding guard skips a shadowing local and finds a captured module binding", async () => {
  const reader = `source_matches:
  - match: 'function reader() { AST_CONTAINS_BINDING(first); }'
    bindings: [reader]
`;
  const source = "const a = 5; function local() { const a = 9; return a; }";
  const members = [
    ["base", structural + "imports: []\n"],
    ["read", reader + "imports: [{module: base}]\n"],
  ];
  const attempt = (label, rest) =>
    runSpec(label, source + rest, members, [], { chunkImports: modulesOf("base", "read") });
  rejected(await attempt("shadow-only", "export const result = local() + a;"), /noMatch/);

  const { out, status, verdict } = await attempt(
    "captured",
    "function capture() { return a; } export const result = local() + capture();"
  );
  assert.equal(status, 0, verdict.reason);
  assert.equal((await import(pathToFileURL(path.join(out, "main/read.mjs")))).reader(), 5);
  assert.equal((await import(pathToFileURL(path.join(out, "main.mjs")))).result, 14);
});

test("binding guards distinguish object assignments from shadowing declarations", async () => {
  const state = `source_matches:
  - match: 'let value = 5;'
    bindings: [value]
  - match: 'function write() { AST_CONTAINS_BINDING(value); }'
    bindings: [write]
`;
  const attempt = (label, body) => {
    const source = `let a = 5;
      function local() { const { x: a = 9 } = {}; return a; }
      function update() { ${body} }
      export const result = update && a + local();`;
    return runSpec(label, source, [["state", state + "imports: []\n"]], [], { chunkImports: modulesOf("state") });
  };
  rejected(await attempt("destructuring-local", "let a; ({ x: a = 9 } = {});"), /noMatch/);
  for (const [label, body, expected] of [
    ["property-write", "({ x: a = 9 } = {});", 9],
    ["rest-write", "({ ...a } = { x: 9 });", { x: 9 }],
  ]) {
    const { out, status, verdict } = await attempt(label, body);
    assert.equal(status, 0, verdict.reason);
    assert.equal((await import(pathToFileURL(path.join(out, "main.mjs")))).result, 14);
    const split = await import(pathToFileURL(path.join(out, "main/state.mjs")));
    assert.equal(split.value, 5);
    split.write();
    assert.deepEqual(split.value, expected);
  }
});

test("interleaved owners keep a checked exchange when exact startup order is impossible", async () => {
  const source = "const a = 2; const b = 3; const c = 9; export const result = a + b + c;";
  const pair = `imports: []
members:
  - name: first
    selector: {binding: {name: a, kind: variable_declarator}}
  - name: last
    selector: {binding: {name: c, kind: variable_declarator}}
`;
  const { entry, out, status, verdict } = await runSpec(
    "interleaved",
    source,
    [["pair", pair], pin(["middle", "b", "second"])],
    [],
    { chunkImports: modulesOf("pair", "middle") }
  );
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const selections = verdict.moves.map(({ target, units }) => ({ target, units }));
  assert.deepEqual(selections, [
    { target: "main/pair.mjs", units: [0, 2] },
    { target: "main/middle.mjs", units: [1] },
  ]);
  const read = async (file) => ({ ...(await import(pathToFileURL(path.join(out, file)))) });
  assert.deepEqual(await read("main.mjs"), { result: 14 });
  assert.deepEqual(await read("main/pair.mjs"), { first: 2, last: 9 });
  assert.deepEqual(await read("main/middle.mjs"), { second: 3 });

  // The same ownership has no exact order. Do not split the pair or silently
  // relax the constraint to the legal exchange used by the selector batch.
  const log = path.join(path.dirname(entry), "exact.json");
  const fixed = path.join(path.dirname(entry), "exact");
  const phases = [
    { target: "main/pair.mjs", units: [0, 2], importOrder: [] },
    { target: "main/middle.mjs", units: [1], importOrder: [] },
  ];
  const imports = { "main.mjs": ["main/pair.mjs", "main/middle.mjs"] };
  writeFileSync(log, JSON.stringify([{ op: "phases", source: "main.mjs", phases, imports }]));
  const result = runDebundle([entry, log, fixed]);
  rejected(
    { out: fixed, status: result.status, verdict: JSON.parse(result.stdout) },
    /phases change startup order at position 1: expected main\.mjs unit 1, found main\.mjs unit 2/
  );
});

test("a strict alias collision must not report refused or unattempted renames", async () => {
  const result = await run(
    "alias-collision",
    "const b = 9, a = 5; export const result = a + b;",
    modulesOf("left", "right"),
    [
      ["left", "a", "shared"],
      ["right", "b", "shared"],
    ]
  );
  rejected(result, /`shared` is the readable name of 2 bindings of chunk main/);
  assert.match(result.verdict.reason, /`a` in `left`, `b` in `right`/);
  assert.match(result.verdict.reason, /Choose distinct readable names across all owners/);
  assert.equal(result.verdict.refusal.operation, 3);
  assert.deepEqual(
    result.verdict.moves.map((move) => move.units),
    [[1], [0]]
  );
  assert.equal(result.verdict.renames, undefined);
});

test("two legal declarations of one spelling cannot pin the first ordinal", async () => {
  const source = "var a = 7; var a = 7; export const result = a + a;";
  const result = await run("duplicate", source, modulesOf("left"), [pins[0]]);
  rejected(result, /main::left: binding a has multiple source declarations; a name pin needs one ordinal/);
  assert.equal(result.verdict.moves, undefined);
});

test("a stale pin cannot fall back to the equal-valued replacement at its old ordinal", async () => {
  const result = await run("stale", "const c = 7, b = 7; export const result = c + b;", modulesOf("left", "right"));
  rejected(result, /main::left: members\[0\] found no match for exact binding `a`/);
  assert.match(result.verdict.reason, /selector\.binding\.name.*source_matches/);
  assert.equal(result.verdict.moves, undefined);
});

test("all structural claimants receive the same source unit witness", async () => {
  for (const anonymous of [true, false]) {
    const names = anonymous ? ["center", "left", "right"] : ["left", "right"];
    const claims = names.map((name) => [
      name,
      "imports: []\nsource_matches:\n" +
        (anonymous
          ? "  - match: 'void 7;'\n    claim_statement: true\n"
          : "  - match: 'const " + name + " = 14;'\n    bindings: [" + name + "]\n"),
    ]);
    const result = await runSpec("witness-" + anonymous, "void 7; const a=14; export {a as result};", claims, [], {
      chunkImports: modulesOf(...names),
    });
    rejected(result, /shares a resolved source unit/);
    const { counts, outcomes } = result.verdict.selectorFailure;
    assert.deepEqual(counts, { unsatisfiable: names.length });
    const selectors = names.map((name) => ({
      logical_module: name,
      entity: anonymous ? { anonymous_statement: 0 } : { export: name },
    }));
    const index = anonymous ? 0 : 1;
    for (const row of outcomes) {
      assert.deepEqual(row.outcome, {
        kind: "unsatisfiable",
        group: selectors[0],
        witness: {
          selectors,
          source_units: [{ source_unit: index, body_index: index, bindings: anonymous ? [] : ["a"] }],
        },
      });
    }
  }
});

test("a grouped template points to its first conflicting capture in binding order", async () => {
  const source = 'void "🦆"; const a = 7; const b = 2, c = 5; export const result = a + b + c;';
  const attempt = (label, value) =>
    runSpec(
      label,
      source,
      [
        [
          "group",
          "imports: []\nsource_matches:\n" +
            `  - match: 'const start = 7; const left = 2, right = ${value};'\n    bindings: [start, right, left]\n`,
        ],
        pin(["second", "b", "secondValue"]),
        pin(["third", "c", "thirdValue"]),
      ],
      [],
      { chunkImports: modulesOf("group", "second", "third") }
    );
  const conflict = await attempt("group-conflict", 5);
  rejected(conflict, /duplicate_claim/);
  const capture = conflict.verdict.selectorFailure.first_conflicting_capture;
  assert.equal(conflict.verdict.selectorFailure.first_mismatch, undefined);
  assert.equal(capture.logical_module, "group");
  assert.equal(capture.selector_index, 0);
  assert.equal(capture.target_position, 1);
  assert.equal(capture.target_binding, "right");
  assert.equal(capture.binding, "c");
  assert.deepEqual(capture.owners, ["group", "third"]);
  assert.equal(source.slice(capture.source_span.start, capture.source_span.end), "c = 5");
  const mismatch = await attempt("group-mismatch", 6);
  rejected(mismatch, /noMatch/);
  assert.equal(mismatch.verdict.selectorFailure.counts.no_match, 3);
  assert.equal(mismatch.verdict.selectorFailure.first_conflicting_capture, undefined);
  const hint = mismatch.verdict.selectorFailure.first_mismatch;
  assert.equal(hint.logical_module, "group");
  assert.equal(hint.selector_index, 0);
  assert.equal(hint.window_start, 1);
  assert.equal(hint.template_index, 1);
  assert.equal(hint.body_index, 2);
  assert.equal(source.slice(hint.source_span.start, hint.source_span.end), "const b = 2, c = 5;");
  const template = "const start = 7; const left = 2, right = 6;";
  assert.equal(template.slice(hint.template_span.start, hint.template_span.end), "const left = 2, right = 6;");
});

test("nearby windows preserve alpha bindings and favor the longest matching prefix", async () => {
  const source = "const a = 7; void 0; const b = 7; void 1; void a; export const result = a + b;";
  const attempt = (label, pattern) =>
    runSpec(
      label,
      source,
      [["group", `imports: []\nsource_matches:\n  - match: '${pattern}'\n    bindings: [start]\n`]],
      [],
      { chunkImports: modulesOf("group") }
    );
  const later = await attempt("later-mismatch", "const start = 7; void 1; void start;");
  rejected(later, /noMatch/);
  const hint = later.verdict.selectorFailure.first_mismatch;
  assert.equal(hint.window_start, 2);
  assert.equal(hint.template_index, 2);
  assert.equal(hint.body_index, 4);
  assert.equal(source.slice(hint.source_span.start, hint.source_span.end), "void a;");
  const first = await attempt("first-mismatch", "const start = 42; void 1;");
  rejected(first, /noMatch/);
  assert.equal(first.verdict.selectorFailure.first_mismatch.template_index, 0);
  assert.equal(first.verdict.selectorFailure.first_mismatch.body_index, 2);
  const unrelated = await attempt("no-near-window", "const start = 42; void 55;");
  rejected(unrelated, /noMatch/);
  assert.equal(unrelated.verdict.selectorFailure.first_mismatch, undefined);
});

test("a gap skips statements without losing the prefix binding or either mismatch range", async () => {
  const template = "const start = 14; STMT_LIST_between; void 1; void start;";
  for (const skipped of [[], ['void "🦆";', "void 9;"]]) {
    const source = ["const b = 0;", "const a = 14;", ...skipped, "void 1;", "void b;", "export { a as result };"].join(
      " "
    );
    const attempt = (name, pattern) =>
      runSpec(
        `gap-${name}-${skipped.length}`,
        source,
        [["group", `imports: []\nsource_matches:\n  - match: '${pattern}'\n    bindings: [start]\n`]],
        [],
        { chunkImports: modulesOf("group") }
      );
    const mismatch = await attempt("miss", template);
    rejected(mismatch, /noMatch/);
    const failure = mismatch.verdict.selectorFailure;
    assert.equal(failure.first_conflicting_capture, undefined);
    const hint = failure.first_mismatch;
    assert.equal(hint.window_start, 1);
    assert.equal(hint.template_index, 3);
    assert.equal(hint.body_index, 3 + skipped.length);
    assert.deepEqual(hint.gap, { template_index: 1, body_start: 2, body_end: 2 + skipped.length });
    assert.equal(template.slice(hint.template_span.start, hint.template_span.end), "void start;");
    assert.equal(source.slice(hint.source_span.start, hint.source_span.end), "void b;");
    const two = await attempt("two", template.replace("void 1;", "void 1; STMT_LIST_more;"));
    rejected(two, /noMatch/);
    assert.equal(two.verdict.selectorFailure.first_mismatch, undefined);
  }
});

test("duplicate pin ownership retains unrelated selector failures", async () => {
  const claims = [
    pin(["left", "a", "first"]),
    pin(["right", "a", "second"]),
    ["missing", "imports: []\nsource_matches:\n  - match: 'const lost = 5;'\n    bindings: [lost]\n"],
  ];
  const result = await runSpec("mixed-claims", "const a=14; export {a as result};", claims, [], {
    chunkImports: modulesOf("left", "right", "missing"),
  });
  rejected(result, /duplicate_claim/);
  assert.deepEqual(result.verdict.selectorFailure.counts, { duplicate_claim: 1, no_match: 1 });
});

test("two owners cannot claim the same declaration under different aliases", async () => {
  const result = await run("claims", "const a = 7, b = 7; export const result = a + b;", modulesOf("left", "right"), [
    pins[0],
    ["right", "a", "second"],
  ]);
  rejected(
    result,
    /duplicate_claim: binding "a".*already claimed by left as .first.; duplicate owner right as .second./
  );
  const { counts, outcomes } = result.verdict.selectorFailure;
  assert.deepEqual(counts, { duplicate_claim: 1 });
  assert.equal(outcomes[0].placement.logical_module, "right");
  assert.deepEqual(outcomes[0].outcome, {
    kind: "duplicate_claim",
    binding: "a",
    declaration: { body_index: 0, kind: "const" },
    claimed_by: { logical_module: "left", entity: { export: "first" } },
  });
  assert.equal(result.verdict.moves, undefined);
});

test("a nested move keeps the original ordinal of the authored binding", async () => {
  const { entry, status, verdict } = await run(
    "nested",
    "const b = 7, a = 7; export const result = a + b;",
    modulesOf("left"),
    [pins[0]]
  );
  assert.equal(status, 0, JSON.stringify(verdict));
  const [{ source, target, units }] = verdict.moves;
  assert.deepEqual(units, [1]);
  // The generated file has a single declaration. Index 0 still belongs to b in the entry.
  for (const ordinal of [1, 0]) {
    const requests = [
      { source, target, units, importOrder: [], imports: { [source]: [target] } },
      {
        source: target,
        target: "inner.mjs",
        units: [ordinal],
        importOrder: [],
        imports: { [target]: ["inner.mjs"], [source]: [target, "inner.mjs"] },
      },
    ];
    const out = path.join(path.dirname(entry), "move-" + ordinal);
    const log = out + ".json";
    writeFileSync(log, JSON.stringify(requests));
    const result = runDebundle([entry, log, out]);
    const response = JSON.parse(result.stdout);
    assert.equal(response.mode, "certified_startup");
    if (ordinal === 0) {
      rejected(
        { out, status: result.status, verdict: response },
        /source unit 0 belongs to .main\.mjs., not .main\/left\.mjs./
      );
    } else {
      assert.equal(result.status, 0, result.stdout);
      assert.equal(response.certificateStartup.candidateCertifiedNormal, true);
      const emitted = await import(pathToFileURL(path.join(out, "main.mjs")));
      assert.deepEqual({ ...emitted }, { result: 14 });
      const inner = await import(pathToFileURL(path.join(out, "inner.mjs")));
      assert.deepEqual({ ...inner }, { a: 7 });
    }
  }
});

test("a nested parameter in an unrelated unit can share a moved binding's display name", async () => {
  const source = "const a=2;function b(n){return n*a}function c(scale){return scale+2}export const result=c(b(6));";
  const members = (factor) => [
    pin(["values", "a", factor]),
    [
      "math",
      `imports: [{module: values}]
members:
  - name: multiply
    selector: {binding: {name: b, kind: function_declaration}}
  - name: offset
    selector: {binding: {name: c, kind: function_declaration}}
`,
    ],
  ];
  const profile = path.join(process.env.TEST_TMPDIR, "standalone.json");
  writeFileSync(profile, JSON.stringify({ version: 1, profile: "standalone_ecmascript" }));
  const flags = ["--lower-all", "--deployment", profile];
  const { status, verdict, out } = await runSpec("separate", source, members("scale"), flags, {
    chunkImports: modulesOf("values", "math"),
  });
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(
    verdict.moves.map((move) => move.units),
    [[0], [1, 2]]
  );
  assert.deepEqual(
    verdict.renames.map((rename) => rename.to),
    ["scale", "multiply", "offset"]
  );
  const math = path.join(out, "main", "math.mjs");
  const text = readFileSync(math, "utf8");
  assert.match(text, /import.*scale/);
  assert.match(text, /function multiply\(n\).*n\s*\*\s*scale/);
  assert.match(text, /function offset\(scale\)/);
  const emitted = await import(pathToFileURL(path.join(out, "main.mjs")));
  assert.deepEqual({ ...emitted }, { result: 14 });

  const bad = await runSpec("capture", source, members("n"), flags, { chunkImports: modulesOf("values", "math") });
  assert.equal(bad.status, 1, JSON.stringify(bad.verdict));
  assert.match(bad.verdict.reason, /already names/);
  assert.doesNotMatch(bad.verdict.reason, /distinct readable names/);
  assert.equal(existsSync(bad.out), false);
});
