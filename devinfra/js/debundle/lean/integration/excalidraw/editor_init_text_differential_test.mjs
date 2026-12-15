import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const input = "😀\uD800x";
function uri(text) {
  try {
    return encodeURIComponent(text);
  } catch (error) {
    return { error: error.name };
  }
}

const regexp = [
  [/^start|\b(end)\b/, "started"],
  [/^start|\b(end)\b/, "later start"],
  [/^start|\b(end)\b/, "the end."],
  [/\b(end)\b/, "_end end_ blend"],
  [/\b(end)\b/i, "End!"],
  [/\b(end)\b/, "End!"],
  [/^start/i, "START"],
  [/^start/i, "\nSTART"],
  [/one|two/i, "xxTWOxx"],
  [/^[^a-z]*[א-ת]/, " .שלום"],
  [/^[^a-z]*[א-ת]/, "aשלום"],
  [/^[^a-z]*[א-ת]/, "\uD800שלום"],
].map(([pattern, text]) => pattern.test(text));

assert.notEqual("i".toLocaleUpperCase("tr"), "i".toLocaleUpperCase("en-US"));
assert.equal("canvas I 42!".toLocaleUpperCase("tr"), "canvas I 42!".toLocaleUpperCase("en-US"));
const native = {
  search: [
    input.startsWith("\uD83D"),
    input.startsWith("\uDE00"),
    "word".startsWith("ord", 1),
    input.includes("\uDE00"),
    input.includes("\uDC00"),
    input.indexOf("\uD800"),
    input.indexOf("x"),
    input.indexOf("z"),
    "".indexOf(""),
  ],
  case: ["INDEX_42".toLowerCase(), "index_42".toUpperCase(), "canvas I 42!".toLocaleUpperCase()],
  regexp,
  uri: ["AZaz09-_.!~*'() +/%?#é😀", "\uD800", "\uDC00"].map(uri),
};

const model = JSON.parse(execFileSync(process.env.EDITOR_INIT_TEXT_TEST, { encoding: "utf8" }));
assert.deepEqual(model, native);
