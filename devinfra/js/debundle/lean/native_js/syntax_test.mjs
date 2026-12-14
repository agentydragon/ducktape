import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";

const file = join(process.env.TEST_TMPDIR, "input.mjs");
const json = join(process.env.TEST_TMPDIR, "program.json");

function run(command, args, status) {
  const result = spawnSync(command, args, { encoding: "utf8" });
  if (result.error) throw result.error;
  assert.equal(result.signal, null);
  assert.equal(result.status, status, `${command}: ${result.stdout}${result.stderr}`);
  return result;
}

function valid(source, output) {
  writeFileSync(file, source);
  assert.equal(run(process.execPath, [file], 0).stdout, output + "\n", source);
  const native = run(process.env.NATIVE_JS, ["parse", file], 0);
  const program = JSON.parse(native.stdout);
  assert.equal(program.sourceText, source);
  writeFileSync(json, native.stdout);
  const footprints = run(process.env.LOWER, [json], 0)
    .stdout.trim()
    .split("\n")
    .map((line) => JSON.parse(line));
  assert.equal(footprints.length, program.body.length);
  assert(footprints.at(-1).rawEager.includes("console"));
  return program;
}

function invalid(marked, reason) {
  const [before, after] = marked.split("§");
  const source = before + after;
  writeFileSync(file, source);
  assert.match(run(process.execPath, [file], 1).stderr, /^SyntaxError:/m, source);
  const native = run(process.env.NATIVE_JS, ["parse", file], 1);
  assert.equal(native.stdout, "");
  assert(
    native.stderr.startsWith(`native-js: source rejected: ${file}: byte ${Buffer.byteLength(before)}: ${reason}`),
    native.stderr
  );
}

// Non-ASCII text distinguishes byte offsets from UTF-16 positions.
for (const target of ["§([x])", "§({x})", "[§([x])]", "[§(x = 0)]", "{k: §({x})}"]) {
  invalid(`/*π*/ let x; (${target} = [1]);`, "parenthesized pattern");
}
invalid("let x; [...x§,] = [1];", "comma after rest element");
invalid("let x; ({...x§,} = {});", "comma after rest property");
invalid("let x; [§...x = []] = [1];", "rest element cannot have a default");
invalid("let x; for ([...x§,] of []) {}", "comma after rest element");
invalid("let x; ({k: [...x§,]} = {});", "comma after rest element");

valid("let x; ([x] = [1]); console.log(x);", "1");
valid("let x; (x) = 2; console.log(x);", "2");
valid("let x; [(x),] = [3]; console.log(x);", "3");
valid("let x; [...[x]] = [4]; console.log(x);", "4");
valid("let x; [x = [...[5],]] = []; console.log(x[0]);", "5");
valid("let x; ({x} = {...{x:6},}); console.log(x);", "6");
valid("let x = []; ([x])[0] = 1; console.log(x.length);", "0");
valid("let x; const a = [...x = [7]]; console.log(a[0]);", "7");

const brand = (expression) => `class C { #x; test(o) { return ${expression}; } } console.log(new C().test(new C()));`;
for (const expression of ["!§#x in o", "typeof §#x in o", "1 + §#x in o", "o < §#x in o", "#x in §#x in o"]) {
  invalid(brand(expression), "private brand requires relational precedence");
}
valid(brand("!(#x in o)"), "false");
valid(brand("1 + (#x in o)"), "2");
const equality = valid(brand("true === #x in o"), "true");
const comparison = equality.body[0].body.body[1].value.body.body[0].argument;
assert.equal(comparison.operator, "===");
assert.equal(comparison.right.operator, "in");
assert.equal(comparison.right.left.type, "PrivateIdentifier");
