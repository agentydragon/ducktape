import * as acorn from "acorn";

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

function renderRanges(name, entries) {
  const pairs = entries.map(([first, last]) => `(0x${first.toString(16)}, 0x${last.toString(16)})`);
  const lines = [];
  for (let i = 0; i < pairs.length; i += 4) lines.push(`  ${pairs.slice(i, i + 4).join(", ")}`);
  return `def ${name} : Array (Nat × Nat) := #[\n${lines.join(",\n")}\n]`;
}

function renderAliases(name, aliases) {
  const lines = [];
  let line = " ";
  for (const alias of aliases.sort()) {
    const token = JSON.stringify(alias) + ",";
    if (line.length + 1 + token.length > 100) {
      lines.push(line);
      line = " ";
    }
    line += " " + token;
  }
  lines.push(line.slice(0, -1));
  return `def ${name} : List String := [\n${lines.join("\n")}\n]`;
}

function aliases(pattern) {
  const match = /^\^\(\?:([A-Za-z_0-9]+(?:\|[A-Za-z_0-9]+)*)\)\$$/.exec(pattern.source);
  if (!match) throw new Error("unexpected Acorn Unicode property table");
  return [...new Set(match[1].split("|"))];
}

const isStart = (cp) => acorn.isIdentifierStart(cp, true);
const startRanges = ranges(isStart);
const extraContinueRanges = ranges(
  (cp) => cp !== 0x200c && cp !== 0x200d && acorn.isIdentifierChar(cp, true) && !isStart(cp)
);

// Use Acorn's validator tables so the host engine's Unicode version has no effect.
const tokenizer = acorn.tokenizer("/a/v", { ecmaVersion: "latest" });
tokenizer.getToken();
const { binary, binaryOfStrings, nonBinary } = tokenizer.regexpState.unicodeProperties;
const categories = aliases(nonBinary.General_Category);
const regexTables = {
  binaryProperties: aliases(binary).filter((alias) => !categories.includes(alias)),
  generalCategories: categories,
  scripts: aliases(nonBinary.Script),
  stringProperties: aliases(binaryOfStrings),
};

process.stdout.write(`module

@[expose] public section

namespace NativeJS.Unicode

${renderRanges("startRanges", startRanges)}

${renderRanges("extraContinueRanges", extraContinueRanges)}

end NativeJS.Unicode

namespace NativeJS.RegExp

${Object.entries(regexTables)
  .map(([name, values]) => renderAliases(name, values))
  .join("\n\n")}

end NativeJS.RegExp

end
`);
