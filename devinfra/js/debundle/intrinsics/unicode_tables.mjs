import { readFileSync } from "node:fs";

const [derived, aliases, binary, strings] = process.argv.slice(2).map((path) => readFileSync(path, "utf8"));

function* records(text) {
  for (const line of text.split("\n")) {
    const data = line.split("#")[0].trim();
    if (data) yield data.split(";").map((field) => field.trim());
  }
}

function identifierPoints(property) {
  const points = new Set();
  for (const [range, name] of records(derived)) {
    if (name !== property) continue;
    const [first, last = first] = range.split("..").map((hex) => Number.parseInt(hex, 16));
    for (let cp = first; cp <= last; cp++) points.add(cp);
  }
  if (!points.size) throw new Error(`missing Unicode property ${property}`);
  return points;
}

function propertyValues(property) {
  const values = new Set();
  for (const [name, ...names] of records(aliases)) {
    if (name === property) for (const alias of names) values.add(alias);
  }
  if (!values.size) throw new Error(`missing Unicode property aliases for ${property}`);
  return [...values];
}

// Only the first column lists spellings allowed in ECMAScript property escapes.
function propertyNames(table) {
  const names = [];
  for (const [, row] of table.matchAll(/<tr>([\s\S]*?)<\/tr>/g)) {
    if (row.includes("<th>")) continue;
    const match = /^\s*<td>`(\w+)`<\/td>/.exec(row);
    if (!match) throw new Error(`unexpected ECMA-262 property row: ${row}`);
    names.push(match[1]);
  }
  if (!names.length) throw new Error("empty ECMA-262 property table");
  return names;
}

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

// ECMAScript's ASCII characters and join controls are handled in Lean.
const start = identifierPoints("ID_Start");
const cont = identifierPoints("ID_Continue");
const startRanges = ranges((cp) => start.has(cp));
const extraContinueRanges = ranges((cp) => cp !== 0x200c && cp !== 0x200d && cont.has(cp) && !start.has(cp));
const regexTables = {
  binaryProperties: propertyNames(binary),
  generalCategories: propertyValues("gc"),
  scripts: propertyValues("sc"),
  stringProperties: propertyNames(strings),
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
