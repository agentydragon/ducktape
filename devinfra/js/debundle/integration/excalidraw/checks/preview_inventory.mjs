import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";
import { acorn } from "../../../frontend/parser.mjs";

const hash = (input) => createHash("sha256").update(input).digest("hex");
const inputs = {
  editor: "fa1cfc7930fe3c0e2b4d95e6cb14ebde21068014cd92db303622509d9a0d455c",
  main: "226df77e1ed19405ba8bcdcf9172aa8b2050d25877e2fd472ebd3864f0cd33d9",
};

function origins(file) {
  const text = readFileSync(file, "utf8");
  assert.equal(hash(text), "a6b43aa298996fa913a0933822e114e178c01d6db935f60a4a81ad32ddc4a915");
  const table = new Map();
  for (const line of text.trimEnd().split("\n").slice(1)) {
    const [chunk, ordinal, kind, , origin, location, name] = line.split("\t");
    table.set(chunk + ":" + ordinal, { kind, origin, location, name });
  }
  return table;
}

// As in ESTreeUnits.split, each declarator has its own source ordinal.
export function units(code) {
  return acorn.parse(code, { sourceType: "module", ecmaVersion: "latest" }).body.flatMap((stmt) => {
    const node = stmt.declaration ?? stmt;
    return node.type === "VariableDeclaration" ? node.declarations : [node];
  });
}
const executable = (node) =>
  !["ImportDeclaration", "ExportNamedDeclaration", "ExportAllDeclaration"].includes(node.type);

// Check body structure independently of local spelling and pretty-printing.
function shape(node, file) {
  return JSON.stringify(node, (k, v) => {
    if (["start", "end", "raw", "shorthand"].includes(k)) return undefined;
    if (v?.type === "ImportExpression" && v.source.type === "Literal" && v.source.value.startsWith(".")) {
      return { ...v, source: path.posix.join(path.posix.dirname(file), v.source.value) };
    }
    if (v?.type === "Identifier") return { type: v.type };
    return typeof v === "bigint" ? String(v) : v;
  });
}

export function verify(expected, text, file, source, renames) {
  const emitted = units(text).filter(executable);
  assert.equal(emitted.length, expected.length, file);
  return expected.map(({ node, ...row }, i) => {
    const actual = emitted[i];
    const label = file + " #" + row.ordinal;
    assert.ok(shape(node, source) === shape(actual, file), "body mismatch: " + label);
    const original = node.id?.name;
    if (original) assert.equal(actual.id?.name, renames.get(original) ?? original, label);
    return { ...row, file, binding: actual.id?.name };
  });
}

function inventory(report, table, bundle, preview) {
  assert.equal(report.status, "accepted");
  const rows = [];
  const targets = new Set();
  for (const [chunk, moves] of Object.entries(Object.groupBy(report.moves, (m) => m.chunk))) {
    const source = moves[0].source;
    const code = readFileSync(path.join(bundle, source), "utf8");
    if (inputs[chunk]) assert.equal(hash(code), inputs[chunk]);
    const placements = new Map();
    for (const move of moves) {
      assert.equal(move.source, source);
      assert.ok(!targets.has(move.target) && move.target !== source);
      targets.add(move.target);
      for (const ordinal of move.units) {
        assert.ok(!placements.has(ordinal));
        placements.set(ordinal, move);
      }
    }
    const chunkRows = [];
    for (const [ordinal, node] of units(code).entries()) {
      const move = placements.get(ordinal);
      placements.delete(ordinal);
      const info = table?.get(chunk + ":" + ordinal);
      if (table && inputs[chunk]) {
        assert.equal(info?.kind, node.type, chunk + ":" + ordinal);
        table.delete(chunk + ":" + ordinal);
      }
      if (!executable(node)) {
        assert.ok(!move);
        continue;
      }
      chunkRows.push({
        chunk,
        ordinal,
        node,
        origin: info?.origin ?? "outside",
        location: info?.location,
        name: info?.name,
        file: move?.target ?? source,
        moved: !!move,
      });
    }
    assert.equal(placements.size, 0);
    const renames = new Map(report.renames.filter((r) => r.chunk === chunk).map((r) => [r.binding, r.to]));
    for (const [file, expected] of Object.entries(Object.groupBy(chunkRows, (r) => r.file))) {
      rows.push(...verify(expected, readFileSync(path.join(preview, file), "utf8"), file, source, renames));
    }
  }
  if (table) assert.equal(table.size, 0);
  return rows;
}

function counts(rows, key) {
  return Object.fromEntries(Object.entries(Object.groupBy(rows, key)).map(([name, group]) => [name, group.length]));
}

export function placement(row) {
  if (!row.moved) return "retained";
  const stem = row.location
    .split(":")[0]
    .replace(/\.tsx?$/, "")
    .toLowerCase();
  const home = row.chunk + "/" + stem;
  if (row.file === home + ".mjs") return "home";
  if (row.file.startsWith(home + "/")) return "fragment";
  return "other";
}

function reportRows(rows) {
  const first = rows.filter((r) => r.origin === "first-party");
  const sources = Object.groupBy(first, (r) => r.location.split(":")[0]);
  const destinations = Object.groupBy(
    rows.filter((r) => r.moved),
    (r) => r.file
  );
  const owners = Object.entries(sources).map(([source, members]) => ({
    source,
    placements: counts(members, placement),
    files: [...new Set(members.map((r) => r.file))],
  }));
  for (const [chunk, group] of Object.entries(Object.groupBy(rows, (r) => r.chunk))) {
    console.log(
      JSON.stringify({
        chunk,
        units: group.length,
        moved: group.filter((r) => r.moved).length,
        origins: counts(group, (r) => r.origin + ":" + (r.moved ? "moved" : "retained")),
        firstParty: counts(
          group.filter((r) => r.origin === "first-party"),
          placement
        ),
      })
    );
  }
  const named = Object.values(destinations).filter((group) => group.some((r) => r.origin === "first-party"));
  console.log(
    JSON.stringify({
      destinations: Object.keys(destinations).length,
      generatedDirectory: counts(
        rows.filter((r) => r.moved && r.file.includes("/generated/")),
        (r) => r.origin
      ),
      contentsOfFirstPartyOutputs: counts(named.flat(), (r) => r.origin),
      firstPartyNames: counts(
        first.filter((r) => r.moved),
        (r) => (!r.binding ? "noSingleBinding" : r.name === r.binding ? "same" : "different")
      ),
      firstPartyOutputs: named.length,
      mixedOrigins: named.filter((group) => group.some((r) => r.origin !== "first-party")).length,
      mixedPaths: named.filter(
        (group) =>
          new Set(group.filter((r) => r.origin === "first-party").map((r) => r.location.split(":")[0])).size > 1
      ).length,
      sourcePaths: owners.length,
      coverage: counts(owners, ({ placements: p }) => {
        if (p.other) return "other";
        if (p.retained) return p.home || p.fragment ? "partial" : "retained";
        return p.fragment ? "fragment" : "home";
      }),
      splitPaths: owners.filter((o) => o.files.length > 1).length,
    })
  );
  if (process.argv.includes("--owners")) for (const owner of owners) console.log(JSON.stringify(owner));
  if (process.argv.includes("--units")) for (const r of rows) console.log(JSON.stringify(r));
}

if (import.meta.main) {
  const report = JSON.parse(readFileSync(process.env.REPORT));
  const preview = process.env.PREVIEW;
  const bundle = path.join(path.dirname(preview), "bundle");
  if (process.argv[2] === "--moves") {
    // The placement report gives target ownership without a source-map table.
    // Count actual executable bodies after verification, excluding re-exports.
    const rows = inventory(report, null, bundle, preview);
    const physical = counts(
      rows.filter((r) => r.moved),
      (r) => r.file
    );
    for (const { chunk, owner, target } of report.moves) {
      console.log(JSON.stringify({ chunk, owner, target, bodies: physical[target] ?? 0 }));
    }
  } else {
    const table = origins(path.resolve(process.env.BUILD_WORKSPACE_DIRECTORY, process.argv[2]));
    reportRows(inventory(report, table, bundle, preview));
  }
}
