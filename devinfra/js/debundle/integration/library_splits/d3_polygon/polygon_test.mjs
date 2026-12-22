import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { replay } from "../operations_ladder/replay.mjs";

function consume(api) {
  // The hull scan needs the cross product from a separate module to discard the interior point.
  const points = [
    [0, 0],
    [2, 1],
    [4, 2],
    [0, 2],
    [4, 0],
  ];
  const hull = api.polygonHull(points);
  assert.equal(hull.length, 4);
  assert.equal(api.polygonArea(hull), 8);
  assert.equal(api.polygonLength(hull), 12);
  assert.deepEqual([...api.polygonCentroid(hull)], [2, 1]);
  assert.equal(api.polygonContains(hull, [2, 1]), true);
  assert.equal(api.polygonContains(hull, [5, 1]), false);
  return { exports: Object.keys(api), hull: Array.from(hull, (point) => points.indexOf(point)) };
}

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-polygon-"));
const { verdict } = await replay(
  output,
  "d3_polygon",
  readFileSync(process.argv[2], "utf8"),
  "b133a0011e6bf3b278dbfec206bd3e237399735f228c4b88bb86f5eb2312cf24",
  consume,
  import.meta.dirname,
  { renames: false }
);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.equal(verdict.renames?.length ?? 0, 0);
