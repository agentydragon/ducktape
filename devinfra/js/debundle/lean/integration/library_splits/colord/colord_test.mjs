import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { replay } from "../operations_ladder/replay.mjs";

function consume({ Colord, colord, extend, getFormat }) {
  const cyan = colord("hsl(0.5turn 100% 50% / 50%)");
  assert.equal(cyan.toHex(), "#00ffff80");
  assert.equal(cyan.invert().alpha(1).toHex(), "#ff0000");
  assert.equal(colord("#f00").lighten(0.1).toHex(), "#ff3333");
  assert.equal(new Colord({ h: 120, s: 100, v: 100 }).toHex(), "#00ff00");

  // Installation through extend must affect both format detection and construction.
  let installs = 0;
  function plugin(Color, parsers) {
    assert.equal(Color, Colord);
    installs++;
    parsers.string.push([(value) => (value === "ink" ? { r: 1, g: 2, b: 3, a: 1 } : null), "ink"]);
  }
  assert.equal(colord("ink").isValid(), false);
  extend([plugin]);
  extend([plugin]);
  assert.equal(installs, 1);
  assert.equal(getFormat("ink"), "ink");
  assert.equal(colord("ink").toHex(), "#010203");
  return colord("rgb(10 20 30)").toHslString();
}

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "colord-"));
const { verdict, graph } = await replay(
  output,
  "colord",
  readFileSync(process.argv[2], "utf8"),
  "e83f97abe065db9490ba5abfffded254f0cac0b83a3a04f68bc1c0e9997c1168",
  (api) => ({ exports: Object.keys(api), hsl: consume(api) }),
  import.meta.dirname,
  { renames: false }
);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.equal(verdict.renames?.length ?? 0, 0);
for (const owner of ["numbers", "rgb", "hex", "hsv", "hsl", "parse", "adjust", "colord", "extend", "random"]) {
  assert.ok(graph.modules.has(`main/${owner}.mjs`), owner);
}
