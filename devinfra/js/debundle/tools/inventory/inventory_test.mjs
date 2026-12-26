import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { inventory } from "./index.mjs";

const source = "chunks/entry.mjs";
const accepted = { status: "accepted", scope: "files", mode: "equivalence-only" };

test("CLI maps the original byte ranges and filters moves by exact source", () => {
  const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
  const report = path.join(process.env.TEST_TMPDIR, "verdict.json");
  const parts = [
    'import { get } from "./dep.mjs";',
    'first = "😀"',
    "second = get(first)",
    "export { second as alias };",
    "second();",
  ];
  writeFileSync(
    entry,
    `\uFEFF// é\r\n${parts[0]}export const ${parts[1]}, /* 中 */ ${parts[2]};\n${parts[3]}${parts[4]}\n`
  );
  const verdict = {
    ...accepted,
    moves: [
      { source: "other/entry.mjs", owner: "other", units: [1, 2, 99] },
      { source, owner: "chosen", units: [2] },
    ],
  };
  writeFileSync(report, JSON.stringify(verdict));
  const result = JSON.parse(execFileSync(process.env.INVENTORY, [entry, "--source", source, "--verdict", report]));
  const bytes = readFileSync(entry);
  assert.equal(result.fileBytes, bytes.length);
  assert.equal(result.movedBytes, Buffer.byteLength(parts[2]));
  assert.equal(result.unclaimedBytes, Buffer.byteLength(parts[1] + parts[4]));
  assert.deepEqual(
    result.units.map((u) => bytes.subarray(u.startByte, u.startByte + u.bytes).toString()),
    parts
  );
  assert.deepEqual(
    result.units.map((u) => [u.ordinal, u.statement, u.declarator, u.owner]),
    [
      [0, 0, null, null],
      [1, 1, 0, null],
      [2, 1, 1, "chosen"],
      [3, 2, null, null],
      [4, 3, null, null],
    ]
  );
  assert.deepEqual(result.units[2].refs, [
    { name: "get", providers: [0] },
    { name: "first", providers: [1] },
  ]);
  assert.deepEqual(result.providers, [{ ordinal: 1, readerBytes: 0, readers: [] }]);
});

test("rank distinct unclaimed reader bytes, excluding shadowing, property names, self and metadata", () => {
  const code = `
    const small = 1;
    const { left, right } = { left: 1, right: 2 };
    function read(small) { return read() + small.left + left + left + right; }
    const also = small + right;
    const moved = left + small;
    export { small, left };
  `;
  const result = inventory(code, source, { ...accepted, moves: [{ source, owner: "existing", units: [4] }] });
  const { units, providers } = result;
  assert.deepEqual(units[1].bindings, ["left", "right"]);
  assert.deepEqual(units[2].refs.map((ref) => ref.name).sort(), ["left", "read", "right"]);
  assert.deepEqual(providers, [
    { ordinal: 1, readerBytes: units[2].bytes + units[3].bytes, readers: [2, 3] },
    { ordinal: 0, readerBytes: units[3].bytes, readers: [3] },
    { ordinal: 2, readerBytes: 0, readers: [] },
    { ordinal: 3, readerBytes: 0, readers: [] },
  ]);
});

test("retain all declaration candidates and distinguish assignments from reads", () => {
  const result = inventory("var x=1, y=0; var x; y=x; x++;", source);
  assert.deepEqual(result.units[3].refs, [{ name: "x", providers: [0, 2] }]);
  assert.deepEqual(result.units[3].writes, [{ name: "y", providers: [1] }]);
  assert.deepEqual(result.units[4].refs, result.units[3].refs);
  assert.deepEqual(result.units[4].writes, result.units[4].refs);
  assert.deepEqual(
    result.providers.map((p) => p.ordinal),
    [0, 2, 1]
  );
  assert.equal(result.movedBytes, 0);
});

test("identify deferred binding assignments without counting write-only uses as readers", () => {
  const code = `
    let state = 0, box = {};
    function set(value) { state = value; ({ state } = box); }
    function other(state) { state = 1; box.state = 2; }
  `;
  const { units, providers } = inventory(code, source);
  assert.deepEqual(
    units.map((u) => u.writes),
    [[], [], [{ name: "state", providers: [0] }], []]
  );
  assert.deepEqual(units[2].refs, [{ name: "box", providers: [1] }]);
  assert.deepEqual(providers[0], { ordinal: 1, readerBytes: units[2].bytes + units[3].bytes, readers: [2, 3] });
  assert.deepEqual(providers[1], { ordinal: 0, readerBytes: 0, readers: [] });
});

test("refuse provisional or mismatched ownership instead of silently marking units unclaimed", () => {
  const code = "import './side.mjs'; const x = 1;";
  const withMoves = (units) => ({ ...accepted, moves: [{ source, owner: "move", units }] });
  for (const status of ["provisional", "rejected", "partial"])
    assert.throws(() => inventory(code, source, { ...withMoves([1]), status }), /accepted/);
  assert.throws(() => inventory(code, source, { ...withMoves([1]), scope: "ast" }), /file verdict/);
  assert.throws(() => inventory(code, "entry.mjs", withMoves([1])), /no verdict source/);
  for (const units of [[0], [2], [-1], ["1"]])
    assert.throws(() => inventory(code, source, withMoves(units)), /invalid executable ordinal/);
  assert.throws(() => inventory(code, source, withMoves([1, 1])), /duplicate move/);
  const empty = { ...accepted, layoutDecisions: { chunks: [{ file: source }] } };
  assert.equal(inventory(code, source, empty).providers[0].ordinal, 1);
});
