// Resolver export in, checked moves out: `operations --placements`.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const source = path.join(import.meta.dirname, "fixtures/resolved/source/main.js");
const placement = JSON.parse(readFileSync(process.env.PLACEMENT, "utf8"));
const tmp = process.env.TEST_TMPDIR;

function split(name, edit = (p) => p, extra = [], flags = [], frontend) {
  const file = path.join(tmp, `${name}.json`);
  writeFileSync(file, JSON.stringify(edit(structuredClone(placement))));
  const out = path.join(tmp, name);
  const result = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", ...flags, "--placements", file, "--chunk", "main=main.js", ...extra, source, out],
    { encoding: "utf8", env: frontend ? { ...process.env, DEBUNDLE_LEAN_JS_FRONTEND: frontend } : process.env }
  );
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { file, out, status: result.status, verdict: JSON.parse(result.stdout) };
}

// Node loads `.js` as a module only under a `"type": "module"` package scope.
async function load(dir, file) {
  writeFileSync(path.join(dir, "package.json"), '{"type":"module"}\n');
  return import(pathToFileURL(path.join(dir, file)));
}

test("one batched move per owner in import order, with derived dependency order", async () => {
  const { out, status, verdict } = split("accepted");
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(
    verdict.moves.map(({ owner, target, units, importOrder }) => ({ owner, target, units, importOrder })),
    [
      { owner: "geometry/size", target: "main/geometry/size.mjs", units: [0, 1], importOrder: [] },
      {
        owner: "geometry/area",
        target: "main/geometry/area.mjs",
        units: [2],
        importOrder: ["main/geometry/size.mjs"],
      },
      {
        owner: "text/describe",
        target: "main/text/describe.mjs",
        units: [4, 5],
        importOrder: ["main/geometry/area.mjs"],
      },
    ]
  );
  assert.deepEqual(verdict.moves[2].members, { 4: { label: "areaLabel" }, 5: { describe: "describeArea" } });
  // A strict run renames only with --renames=on.
  assert.equal(verdict.renames, undefined);

  const original = path.join(tmp, "original");
  mkdirSync(original);
  copyFileSync(source, path.join(original, "main.js"));
  const before = await load(original, "main.js");
  const after = await load(out, "main.js");
  assert.deepEqual(Object.keys(after).sort(), Object.keys(before).sort());
  assert.equal(after.describe(), before.describe());
  assert.equal(after.width, before.width);
});

test("an excluded owner's units stay in the chunk and later moves import it", () => {
  const { verdict } = split("excluded", undefined, ["--exclude", "main::geometry/area"]);
  // The back edge to `area` may be refused, but never for a wrong import list.
  assert.doesNotMatch(verdict.reason ?? "", /dependency import order/);
  assert.deepEqual(
    verdict.moves.map(({ owner, importOrder }) => [owner, importOrder]),
    [
      ["geometry/size", []],
      ["text/describe", ["main.js"]],
    ]
  );
});

const renamed = (verdict) => verdict.renames.map(({ module, binding, to }) => [module, binding, to]);
const refusedRenames = (verdict) =>
  verdict.refused
    .filter(({ request }) => request.op === "rename")
    .map(({ operation, request, category }) => [operation, request.binding, request.to, category]);

test("--keep-going renames moved members after the moves and refuses the rest per rename", async () => {
  const { out, status, verdict } = split("renamed", undefined, [], ["--keep-going"]);
  assert.equal(status, 2, JSON.stringify(verdict));
  assert.equal(verdict.status, "partial");
  assert.deepEqual(
    verdict.moves.map(({ owner }) => owner),
    ["geometry/size", "geometry/area", "text/describe"]
  );
  // Renames follow the three moves, in move order.
  assert.deepEqual(verdict.accepted, [1, 2, 3, 4, 6, 7, 8]);
  assert.deepEqual(renamed(verdict), [
    ["main/geometry/size.mjs", "width", "boardWidth"],
    ["main/geometry/area.mjs", "area", "scaledArea"],
    ["main/text/describe.mjs", "label", "areaLabel"],
    ["main/text/describe.mjs", "describe", "describeArea"],
  ]);
  assert.deepEqual(refusedRenames(verdict), [[5, "height", "label", "collision"]]);

  const files = tree(out);
  assert.match(files["main/geometry/size.mjs"], /\bboardWidth\b/);
  assert.doesNotMatch(files["main/geometry/size.mjs"], /\bwidth = /);
  assert.match(files["main/text/describe.mjs"], /\bareaLabel\b/);
  assert.match(files["main/geometry/area.mjs"], /\bscaledArea = /);
  assert.doesNotMatch(files["main/geometry/area.mjs"], /\barea = /);
  // The original module's public names are unchanged.
  assert.match(files["main.js"], /\bwidth\b/);

  const original = path.join(tmp, "renamed-original");
  mkdirSync(original);
  copyFileSync(source, path.join(original, "main.js"));
  const before = await load(original, "main.js");
  const after = await load(out, "main.js");
  assert.deepEqual(Object.keys(after).sort(), Object.keys(before).sort());
  assert.equal(after.describe(), before.describe());
  assert.equal(after.width, before.width);
  // The export keeps its public name; the function shows its new one.
  assert.equal(before.describe.name, "describe");
  assert.equal(after.describe.name, "describeArea");
});

test("two members claiming one readable name are both refused", () => {
  const { status, verdict } = split(
    "duplicate",
    (p) => {
      p.units[0].members = { width: "areaLabel" };
      return p;
    },
    [],
    ["--keep-going"]
  );
  assert.equal(status, 2, JSON.stringify(verdict));
  assert.deepEqual(renamed(verdict), [
    ["main/geometry/area.mjs", "area", "scaledArea"],
    ["main/text/describe.mjs", "describe", "describeArea"],
  ]);
  assert.deepEqual(
    refusedRenames(verdict).filter(([, , to]) => to === "areaLabel"),
    [
      [4, "width", "areaLabel", "duplicate-name"],
      [7, "label", "areaLabel", "duplicate-name"],
    ]
  );
  const duplicateClaims = verdict.refused.filter(({ category }) => category === "duplicate-name");
  for (const { reason } of duplicateClaims) {
    assert.equal(reason, "`areaLabel` is the readable name of 2 bindings of chunk main: `width`, `label`");
  }
});

test("a strict run with --renames=on refuses on the first refused rename", () => {
  const { out, status, verdict } = split("strict-renames", undefined, [], ["--renames=on"]);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /^operation 5: `label` already names/);
  assert.equal(existsSync(out), false);
});

function tree(dir) {
  return Object.fromEntries(
    readdirSync(dir, { recursive: true, withFileTypes: true })
      .filter((entry) => entry.isFile())
      .map((entry) => path.relative(dir, path.join(entry.parentPath, entry.name)))
      .toSorted()
      .map((file) => [file, readFileSync(path.join(dir, file), "utf8")])
  );
}

test("owner by owner, the moves publish the same modules as one batch", () => {
  const batch = split("batch");
  const sequential = split("sequential", undefined, ["--sequential"]);
  assert.equal(sequential.status, 0, JSON.stringify(sequential.verdict));
  assert.deepEqual(sequential.verdict.moves, batch.verdict.moves);
  assert.deepEqual(tree(sequential.out), tree(batch.out));
});

test("--keep-going leaves a refused owner in its chunk, as --exclude does", () => {
  // With `area` excluded, `describe` needs a back edge into the chunk and is refused.
  const excluded = ["--exclude", "main::geometry/area"];
  const kept = split("keep-going", undefined, excluded, ["--keep-going", "--renames=off"]);
  assert.equal(kept.status, 2, JSON.stringify(kept.verdict));
  assert.equal(kept.verdict.status, "partial");
  // The whole batch is refused first and implicates `describe`; the owners are then checked one at a time.
  assert.deepEqual(kept.verdict.batchRefusal.implicated, [2]);
  assert.deepEqual(kept.verdict.accepted, [1]);
  assert.deepEqual(
    kept.verdict.refused.map(({ operation, request }) => [operation, request.owner, request.units]),
    [[2, "text/describe", [4, 5]]]
  );
  assert.deepEqual(
    kept.verdict.moves.map(({ owner }) => owner),
    ["geometry/size"]
  );
  // Each refusal names the binding left behind, who reads it and why it stayed.
  const area = {
    readerModule: "main/text/describe.mjs",
    readerChunk: "main",
    readerOwner: "text/describe",
    readerUnits: [5],
    binding: "area",
    readable: "scaledArea",
    chunk: "main",
    module: "main.js",
    declaringUnit: 2,
    status: "excluded",
    owner: "geometry/area",
  };
  assert.deepEqual(kept.verdict.batchRefusal.missingDependencies, [area], JSON.stringify(kept.verdict));
  assert.deepEqual(kept.verdict.refused[0].missingDependencies, [area]);
  assert.equal(kept.verdict.refused[0].primaryCause, "excluded-dependency");
  assert.match(
    kept.verdict.refused[0].reason,
    /^main::text\/describe reads 1 binding\(s\) left in its chunk: `area` \(scaledArea\), unit 2, owned by geometry\/area, excluded \(checker: /
  );
  const strict = split("keep-going-strict", undefined, [...excluded, "--exclude", "main::text/describe"]);
  assert.equal(strict.status, 0, JSON.stringify(strict.verdict));
  assert.deepEqual(kept.verdict.moves, strict.verdict.moves);
  assert.deepEqual(tree(kept.out), tree(strict.out));
});

// Owners in this order, each keeping its units.
const reorder = (order) => (p) => ({ ...p, import_order: order });
const dependencies = (refusal) =>
  refusal.missingDependencies.map(({ readerOwner, binding, declaringUnit, status, owner }) => [
    readerOwner,
    binding,
    declaringUnit,
    status,
    owner,
  ]);

test("a back edge to a unit no owner claims is a spec gap", () => {
  const { status, verdict } = split("unclaimed", (p) => {
    p.units[2] = { ordinal: 2, owner: null };
    return reorder(["geometry/size", "text/describe"])(p);
  });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.refusal.primaryCause, "unclaimed");
  assert.deepEqual(dependencies(verdict.refusal), [["text/describe", "area", 2, "unclaimed", undefined]]);
  assert.match(verdict.refusal.reason, /`area`, unit 2, unclaimed/);
});

test("a back edge to an owner whose move was refused is a dependency refusal", () => {
  const { status, verdict } = split(
    "dependency-refused",
    (p) => ({ ...p, module_imports: { "geometry/area": [] } }),
    [],
    ["--keep-going", "--renames=off"]
  );
  assert.equal(status, 2, JSON.stringify(verdict));
  const refused = verdict.refused.find(({ request }) => request.owner === "text/describe");
  assert.ok(refused, JSON.stringify(verdict.refused));
  assert.equal(refused.missingDependencies[0].status, "refused");
  assert.equal(refused.primaryCause, "dependency-refused");
});

test("an owner read from a later position in import order moves first", async () => {
  // `describe` reads the later `area`, which reads `size`: no cycle, so each moves alone, read owners first.
  const run = split("run", reorder(["text/describe", "geometry/size", "geometry/area"]), ["--sequential"]);
  assert.equal(run.status, 0, JSON.stringify(run.verdict));
  assert.deepEqual(
    run.verdict.moves.map(({ owner, importOrder }) => [owner, importOrder]),
    [
      ["geometry/size", []],
      ["geometry/area", ["main/geometry/size.mjs"]],
      ["text/describe", ["main/geometry/area.mjs"]],
    ]
  );
  const original = path.join(tmp, "run-original");
  mkdirSync(original);
  copyFileSync(source, path.join(original, "main.js"));
  const before = await load(original, "main.js");
  const after = await load(run.out, "main.js");
  assert.equal(after.describe(), before.describe());
});

// The spec's `imports:` lists, as the resolver passes them through.
const authored = (lists) => (p) => ({ ...p, module_imports: lists });

test("placement errors identify the input and the failing JSON path", () => {
  const cases = [
    [
      "owner",
      (p) => {
        p.units[1].owner = 7;
        return p;
      },
      "units[1].owner: expected a string or null",
    ],
    [
      "ordinal",
      (p) => {
        p.units[1].ordinal = "1";
        return p;
      },
      "units[1].ordinal: expected a natural number",
    ],
    [
      "missing-owner",
      (p) => {
        delete p.units[1].owner;
        return p;
      },
      "units[1].owner: missing required field",
    ],
    [
      "member",
      (p) => {
        p.units[0].members = { width: 5 };
        return p;
      },
      'units[0].members["width"]: expected a string',
    ],
    ["source", (p) => ({ ...p, source_sha256: 42 }), "source_sha256: expected a string"],
    [
      "order",
      (p) => {
        p.import_order[1] = false;
        return p;
      },
      "import_order[1]: expected a string",
    ],
    [
      "import",
      authored({ "text/describe": [{ module: 7 }] }),
      'module_imports["text/describe"][0]: imports: expected one string',
    ],
    [
      "bad-ordinal",
      (p) => {
        p.units[1].ordinal = 9;
        return p;
      },
      "units[1].ordinal: expected consecutive source-unit ordinals",
    ],
    [
      "unknown-owner",
      (p) => {
        p.units[1].owner = "unknown";
        return p;
      },
      "units[1].owner: resolved owner unknown absent",
    ],
    [
      "unknown-member",
      (p) => {
        p.units[0].members = { missing: "readable" };
        return p;
      },
      'units[0].members["missing"]: the resolver',
    ],
  ];
  for (const [name, edit, expected] of cases) {
    const { file, out, status, verdict } = split(`path-${name}`, edit);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.ok(verdict.reason.startsWith(`${file}: ${expected}`), verdict.reason);
    assert.equal(existsSync(out), false);
  }

  const batch = split("path-batch", (p) => ({
    placements: [p, { ...structuredClone(p), units: p.units.map((u, i) => (i === 1 ? { ...u, owner: false } : u)) }],
  }));
  assert.equal(batch.status, 1, JSON.stringify(batch.verdict));
  assert.ok(batch.verdict.reason.startsWith(`${batch.file}: placements[1].units[1].owner: expected a string or null`));
  assert.equal(existsSync(batch.out), false);

  const batchCensus = split("path-batch-census", (p) => ({ placements: [{ ...p, units: p.units.slice(1) }] }));
  assert.equal(batchCensus.status, 1, JSON.stringify(batchCensus.verdict));
  assert.ok(
    batchCensus.verdict.reason.startsWith(
      `${batchCensus.file}: placements[0].units: resolved placement unit count differs`
    )
  );
  assert.equal(existsSync(batchCensus.out), false);

  const file = path.join(tmp, "path-invalid-json.json");
  const out = path.join(tmp, "path-invalid-json");
  writeFileSync(file, "{");
  const malformed = spawnSync(process.env.OPERATIONS, ["--placements", file, "--chunk", "main=main.js", source, out], {
    encoding: "utf8",
  });
  assert.equal(malformed.status, 1, malformed.stderr);
  assert.ok(JSON.parse(malformed.stdout).reason.startsWith(`${file}: `));
  assert.equal(existsSync(out), false);
});

test("an authored import list replaces the derived one", () => {
  const { status, verdict } = split(
    "authored",
    authored({ "text/describe": [{ module: "geometry/area" }, { module: "geometry/size" }] })
  );
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(verdict.moves[2].importOrder, ["main/geometry/area.mjs", "main/geometry/size.mjs"]);
});

test("authored imports accept only string chunk and module keys", () => {
  const bad = [
    { module: "geometry/area", chunk: 7 },
    { module: 7, chunk: "main" },
    { module: "geometry/area", chunk: "main", extra: true },
    { module: "geometry/area", extra: true },
    { module: 7 },
    {},
  ];
  for (const [i, entry] of bad.entries()) {
    const { out, status, verdict } = split(`bad-import-${i}`, authored({ "text/describe": [entry] }));
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, /imports: expected one string `module` or `chunk` key/);
    assert.equal(existsSync(out), false);
  }

  const excluded = split(
    "bad-excluded-import",
    authored({ "geometry/area": [{ module: "geometry/size", extra: true }] }),
    ["--exclude", "main::geometry/area"]
  );
  assert.equal(excluded.status, 1, JSON.stringify(excluded.verdict));
  assert.match(excluded.verdict.reason, /imports: expected one string `module` or `chunk` key/);
  assert.equal(existsSync(excluded.out), false);
});

test("an authored import list that conflicts with the layout is refused, never repaired", () => {
  const missing = split("authored-missing", authored({ "text/describe": [{ module: "geometry/size" }] }));
  assert.equal(missing.status, 1, JSON.stringify(missing.verdict));
  assert.match(
    missing.verdict.reason,
    /main\/text\/describe\.mjs: imports: missing main\/geometry\/area\.mjs \(read by units \[5\]\)/
  );

  // Any other refusal names the authored list and the derived one.
  const hinted = split(
    "authored-hint",
    authored({ "text/describe": [{ chunk: "main" }, { module: "geometry/size" }] }),
    ["--exclude", "main::geometry/area"]
  );
  assert.equal(hinted.status, 1, JSON.stringify(hinted.verdict));
  assert.match(
    hinted.verdict.reason,
    /^operation 1: main::text\/describe: authored imports \[main\.js, main\/geometry\/size\.mjs\]; derived list would be \[main\.js\] \(/
  );

  const unbound = split("authored-unbound", authored({ "text/describe": [{ chunk: "vendor" }] }));
  assert.equal(unbound.status, 1, JSON.stringify(unbound.verdict));
  assert.match(unbound.verdict.reason, /imports: chunk `vendor` has no --chunk binding/);
});

test("a refused import-cycle step is a note, and each of its owners has one final status", () => {
  // `size` (with `describe`) and `area` (with `label`) read each other: one step. An authored
  // list without `size` refuses it, and then each owner on its own.
  const owners = ["geometry/size", "geometry/size", "geometry/area", "geometry/size", "geometry/area", "geometry/size"];
  const { status, verdict } = split(
    "cycle-step",
    (p) => ({
      ...p,
      import_order: ["geometry/size", "geometry/area"],
      units: p.units.map((unit, i) => ({ ordinal: i, owner: owners[i] ?? null })),
      module_imports: { "geometry/area": [{ chunk: "main" }] },
    }),
    [],
    ["--keep-going", "--renames=off"]
  );
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.ok(verdict.cycleStepRefusals, JSON.stringify(verdict));
  const [step] = verdict.cycleStepRefusals;
  assert.deepEqual(step.owners, ["main::geometry/size", "main::geometry/area"]);
  assert.match(step.reason, /main\/geometry\/area\.mjs: imports: missing main\/geometry\/size\.mjs/);
  assert.deepEqual(
    verdict.refused.map(({ request, cycleStepRefusal }) => [request.owner, cycleStepRefusal]),
    [
      ["geometry/size", step.reason],
      ["geometry/area", step.reason],
    ]
  );
});

test("refuse an export that does not identify the input", () => {
  for (const [name, edit, reason] of [
    ["digest", (p) => ({ ...p, source_sha256: "0".repeat(64) }), /source_sha256 differs/],
    ["census", (p) => ({ ...p, units: p.units.slice(1) }), /unit count differs/],
    [
      "members",
      (p) => {
        p.units[0].members = { height: "boardHeight" };
        return p;
      },
      /disagree on source unit 0: it does not declare `height`/,
    ],
  ]) {
    const { out, status, verdict } = split(name, edit);
    assert.equal(status, 1, name);
    assert.equal(verdict.status, "rejected", name);
    assert.match(verdict.reason, reason, name);
    assert.equal(existsSync(out), false, name);
  }
});

test("authenticate a resolved placement on the native path", () => {
  const acorn = split("digest-acorn", undefined, [], [], "acorn");
  const native = split("digest-native", undefined, [], [], "native");
  assert.equal(acorn.status, 0, JSON.stringify(acorn.verdict));
  assert.equal(native.status, 0, JSON.stringify(native.verdict));
  assert.deepEqual(tree(native.out), tree(acorn.out));

  const changed = split("digest-native-mismatch", (p) => ({ ...p, source_sha256: "0".repeat(64) }), [], [], "native");
  assert.equal(changed.status, 1);
  assert.match(changed.verdict.reason, /source_sha256 differs from source bytes/);
  assert.equal(existsSync(changed.out), false);
});

test("authored selectors resolve in Lean and execute the emitted modules", async () => {
  const out = path.join(tmp, "lean-authored");
  const config = path.join(import.meta.dirname, "fixtures/resolved/config.yaml");
  const modules = path.join(import.meta.dirname, "fixtures/resolved/modules");
  const result = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--spec-config", config, "--modules-root", modules, "--chunk", "main=main.js", source, out],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(result.status, 0, JSON.stringify(verdict));
  const expected = split("authored-rust-reference");
  assert.equal(expected.status, 0, JSON.stringify(expected.verdict));
  assert.deepEqual(verdict.moves, expected.verdict.moves);
  const actual = await load(out, "main.js");
  const reference = await load(expected.out, "main.js");
  assert.deepEqual(Object.keys(actual).sort(), Object.keys(reference).sort());
  assert.equal(actual.describe(), reference.describe());
  assert.equal(actual.width, reference.width);

  const unknownOut = path.join(tmp, "lean-authored-unknown-owner");
  const unknown = spawnSync(
    process.env.OPERATIONS,
    [
      "--spec-config",
      config,
      "--modules-root",
      modules,
      "--chunk",
      "main=main.js",
      "--exclude",
      "main::geometry/missing",
      source,
      unknownOut,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(unknown.error);
  assert.equal(unknown.signal, null, unknown.stderr);
  assert.equal(unknown.status, 1, unknown.stdout);
  const unknownVerdict = JSON.parse(unknown.stdout);
  assert.equal(unknownVerdict.status, "rejected");
  assert.match(unknownVerdict.reason, /excluded owner main::geometry\/missing is not in any resolved import order/);
  assert.equal(existsSync(unknownOut), false);
});

test("the original chunk declares its exact requests using qualified owner references", async () => {
  const requests = ["text/describe", "geometry/area", "geometry/size"];
  const run = split("chunk-requests", (p) => ({
    ...p,
    chunk_imports: requests.map((module) => ({ chunk: "main", module })),
  }));
  assert.equal(run.status, 0, JSON.stringify(run.verdict));
  const emitted = readFileSync(path.join(run.out, "main.js"), "utf8");
  assert.deepEqual(
    [...emitted.matchAll(/^import .*?["']\.\/main\/(.*?)\.mjs["']/gm)].map((m) => m[1]),
    requests
  );
  assert.equal((await load(run.out, "main.js")).describe(), "area: 42");
});

test("an explicitly empty chunk list refuses missing providers", () => {
  const run = split("empty-chunk-requests", (p) => ({ ...p, chunk_imports: [] }));
  assert.equal(run.status, 1, JSON.stringify(run.verdict));
  assert.match(run.verdict.reason, /missing/);
  assert.equal(existsSync(run.out), false);
});

test("chunk requests validate qualified reference fields and chunk bindings", () => {
  for (const [name, entry, reason] of [
    ["bad-shape", { chunk: false, module: "geometry/size" }, /chunk_imports\[0\]/],
    ["extra-field", { chunk: "main", module: "geometry/size", x: 2 }, /chunk_imports\[0\]/],
    ["unbound", { chunk: "absent", module: "geometry/size" }, /chunk `absent` has no --chunk binding/],
  ]) {
    const run = split(name, (p) => ({ ...p, chunk_imports: [entry] }));
    assert.equal(run.status, 1, JSON.stringify(run.verdict));
    assert.match(run.verdict.reason, reason);
    assert.equal(existsSync(run.out), false);
  }
});

test("a chunk with no moves can request a generated owner from a nested provider chunk", async () => {
  const dir = path.join(tmp, "nested-provider");
  mkdirSync(path.join(dir, "lib"), { recursive: true });
  copyFileSync(source, path.join(dir, "lib", "input.js"));
  const main = path.join(dir, "main.js");
  const wrapper = 'import { describe } from "./lib/input.js";\nexport { describe };\n';
  writeFileSync(main, wrapper);
  const file = path.join(dir, "placements.json");
  writeFileSync(
    file,
    JSON.stringify({
      placements: [
        {
          chunk_id: "main",
          source_sha256: createHash("sha256").update(wrapper).digest("hex"),
          import_order: [],
          units: [
            { ordinal: 0, owner: null },
            { ordinal: 1, owner: null },
          ],
          chunk_imports: [{ chunk: "provider", module: "text/describe" }, { chunk: "provider" }],
        },
        { ...placement, chunk_id: "provider" },
      ],
    })
  );
  const out = path.join(dir, "out");
  const run = spawnSync(
    process.env.OPERATIONS,
    [
      "--placement-only",
      "--placements",
      file,
      "--chunk",
      "main=main.js",
      "--chunk",
      "provider=lib/input.js",
      main,
      out,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const emitted = readFileSync(path.join(out, "main.js"), "utf8");
  assert.ok(emitted.indexOf("./lib/provider/text/describe.mjs") >= 0);
  assert.ok(emitted.indexOf("./lib/provider/text/describe.mjs") < emitted.indexOf("./lib/input.js"));
  assert.equal((await load(out, "main.js")).describe(), "area: 42");
});

test("authored chunk imports preserve the checked order of provider effects", async () => {
  const dir = path.join(tmp, "authored-chunk-requests");
  mkdirSync(path.join(dir, "lib"), { recursive: true });
  copyFileSync(source, path.join(dir, "lib", "input.js"));
  writeFileSync(path.join(dir, "before.js"), 'console.log("before");\n');
  const entry = path.join(dir, "main.js");
  writeFileSync(entry, 'import "./before.js";\nimport { describe } from "./lib/input.js";\nexport { describe };\n');
  const modules = path.join(import.meta.dirname, "fixtures/resolved/modules");
  const before = { chunk: "before" };
  const providerOwner = { chunk: "provider", module: "text/describe" };
  const provider = { chunk: "provider" };

  function run(name, imports) {
    const config = path.join(dir, `${name}.yaml`);
    writeFileSync(
      config,
      `main_chunk_id: main
module_roots: {main: provider}
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode:
  main: {kind: inline_in_entry}
  provider: {kind: inline_in_entry}
import_order:
  main: []
  provider: [geometry/size, geometry/area, text/describe]
chunk_imports:
  main: ${JSON.stringify(imports)}
`
    );
    const out = path.join(dir, name);
    const result = spawnSync(
      process.env.OPERATIONS,
      [
        "--placement-only",
        "--spec-config",
        config,
        "--modules-root",
        modules,
        "--chunk",
        "main=main.js",
        "--chunk",
        "before=before.js",
        "--chunk",
        "provider=lib/input.js",
        entry,
        out,
      ],
      { encoding: "utf8" }
    );
    assert.ifError(result.error);
    assert.equal(result.signal, null, result.stderr);
    return { out, status: result.status, verdict: JSON.parse(result.stdout) };
  }

  const accepted = run("ordered", [before, providerOwner, provider]);
  assert.equal(accepted.status, 0, JSON.stringify(accepted.verdict));
  const emitted = readFileSync(path.join(accepted.out, "main.js"), "utf8");
  assert.deepEqual(
    [...emitted.matchAll(/^import .*?["'](.+?)["']/gm)].map((match) => match[1]),
    ["./before.js", "./lib/provider/text/describe.mjs", "./lib/input.js"]
  );
  assert.equal((await load(accepted.out, "main.js")).describe(), "area: 42");

  const missing = run("missing-provider", [before, providerOwner]);
  assert.equal(missing.status, 1, JSON.stringify(missing.verdict));
  assert.equal(missing.verdict.status, "rejected");
  assert.equal(existsSync(missing.out), false);

  const swapped = run("reordered-providers", [providerOwner, provider, before]);
  assert.equal(swapped.status, 1, JSON.stringify(swapped.verdict));
  assert.equal(swapped.verdict.status, "rejected");
  assert.equal(existsSync(swapped.out), false);
});
