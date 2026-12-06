import { readFileSync, writeFileSync } from "node:fs";
import { acorn } from "../translation/parser.mjs";

// Acorn owns the Unicode version; keep ECMAScript's ZWNJ/ZWJ handling in Lean.
function ranges(predicate) {
  const result = [];
  let first;
  for (let cp = 0x80; cp <= 0x110000; cp++) {
    if (cp < 0x110000 && predicate(cp)) {
      first ??= cp;
    } else if (first !== undefined) {
      result.push([first, cp - 1]);
      first = undefined;
    }
  }
  return result;
}

function render(name, entries) {
  const pairs = entries.map(([first, last]) => `(0x${first.toString(16)}, 0x${last.toString(16)})`);
  const lines = [];
  for (let i = 0; i < pairs.length; i += 4) lines.push(`  ${pairs.slice(i, i + 4).join(", ")}`);
  return `private def ${name} : Array (Nat × Nat) := #[\n${lines.join(",\n")}\n]`;
}

function update(source, name, entries) {
  const pattern = new RegExp(`private def ${name} : Array \\(Nat × Nat\\) := #\\[\\n[\\s\\S]*?\\n\\]`);
  if (!pattern.test(source)) throw new Error(`cannot find ${name} in Unicode.lean`);
  return source.replace(pattern, () => render(name, entries));
}

const [mode, file] = process.env.UNICODE_FILE ? ["--check", process.env.UNICODE_FILE] : process.argv.slice(2);
if (!["--check", "--write"].includes(mode) || !file) {
  throw new Error("usage: unicode_tables.mjs (--check|--write) path/to/Unicode.lean");
}
const original = readFileSync(file, "utf8");
const isStart = (cp) => acorn.isIdentifierStart(cp, true);
const start = ranges(isStart);
const extra = ranges((cp) => cp !== 0x200c && cp !== 0x200d && acorn.isIdentifierChar(cp, true) && !isStart(cp));
const generated = update(update(original, "startRanges", start), "extraContinueRanges", extra);
if (mode === "--write") writeFileSync(file, generated);
else if (original !== generated) throw new Error("Unicode identifier tables differ from pinned Acorn; regenerate them");
