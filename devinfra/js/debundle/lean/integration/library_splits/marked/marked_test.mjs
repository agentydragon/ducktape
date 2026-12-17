import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { replay } from "../operations_ladder/replay.mjs";

function consume(api) {
  return {
    exports: Object.keys(api),
    block: api.parse("# Heading\n\n- **one**\n- [two](https://example.org)\n"),
    inline: api.parseInline("A ~~small~~ *test* with `code`"),
  };
}

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "marked-"));
const { verdict, graph } = await replay(
  output,
  "marked",
  readFileSync(new URL(import.meta.resolve("marked")), "utf8"),
  "bf0068ef0cdeb934b4326fb2aa4fa76ef590537d967b24b9a9dd3bac38420371",
  consume,
  import.meta.dirname
);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.ok(graph.modules.size > 1, "entry did not load a split");
