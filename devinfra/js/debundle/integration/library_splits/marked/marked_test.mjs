import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { replay } from "../operations_ladder/replay.mjs";

function consume(api) {
  const seen = [];
  const custom = new api.Marked({
    walkTokens(token) {
      if (token.type === "text") {
        seen.push(token.text);
        token.text = token.text.toUpperCase();
      }
    },
  });
  const render = custom.parseInline;
  assert.equal(render("**one**"), "<strong>ONE</strong>");
  assert.equal(api.parseInline("**one**"), "<strong>one</strong>");
  assert.equal(render("*two*"), "<em>TWO</em>");
  assert.deepEqual(seen, ["one", "two"]);
  return {
    exports: Object.keys(api),
    block: api.parse("# Heading\n\n- **one**\n- [two](https://example.org)\n"),
    inline: api.parseInline("A ~~small~~ *test* with `code`"),
  };
}

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "marked-"));
const { verdict } = await replay(
  output,
  "marked",
  readFileSync(new URL(import.meta.resolve("marked")), "utf8"),
  "bf0068ef0cdeb934b4326fb2aa4fa76ef590537d967b24b9a9dd3bac38420371",
  consume,
  import.meta.dirname
);
assert.equal(verdict.status, "accepted", verdict.reason);
