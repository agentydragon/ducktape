import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";

function parseSource(source) {
  const file = path.join(process.env.TEST_TMPDIR, "projection.mjs");
  writeFileSync(file, source);
  return parseModule(file);
}

for (const [file, ordinal] of process.argv.slice(2).map((s) => s.split(":"))) {
  const ast = parseModule(file);
  const unit = topLevelStatements(ast)[Number(ordinal)];
  const sites = JSON.parse(execFileSync(process.env.NATIVE_JS, ["label-sites", file]));
  const labels = sites.filter(({ start, end }) => unit.start <= start && end <= unit.end);
  assert.equal(labels.length, 1);
  const [{ name, start, end }] = labels;
  // Preserve the original labeled statement byte for byte, but project it out
  // of its enclosing function. This measures lowering, not whole-library execution.
  const source = ast.sourceText.slice(start, end);
  const snapshot = parseSource(source);
  assert.equal(snapshot.body[0].label.name, name);
  const input = path.join(process.env.TEST_TMPDIR, `label-${ordinal}.json`);
  writeFileSync(input, JSON.stringify(snapshot));
  const census = JSON.parse(execFileSync(process.env.COREJS, ["--lowering-census", input], { encoding: "utf8" }));
  assert.deepEqual(census.lowering_refusals, [
    {
      unit: 0,
      reason: "unsupported global nonASCIIwhitespace",
      cause: { kind: "unsupported_global", name: "nonASCIIwhitespace" },
    },
  ]);
  console.log(JSON.stringify({ file, ordinal, label: name, census }));

  // Supply explicit lexical collaborators to exercise the unchanged loop in a
  // small receiver. The corpus module and its actual globals are not modeled.
  for (const codes of [
    [32, 32, 47, 120],
    [32, 10, 88],
  ]) {
    const program = `const nonASCIIwhitespace = { test() { return false; } };
      const String = { fromCharCode(ch) { return ""; } };
      const codes = ${JSON.stringify(codes)};
      function scan() { ${source} }
      const input = { length: ${codes.length}, charCodeAt(i) { return codes[i]; } };
      const p = { pos: 0, input, options: { locations: false }, scan };
      p.scan(); throw p.pos;`;
    let node;
    try {
      await import(`data:text/javascript,${encodeURIComponent(program)}`);
      node = ["normal", ""];
    } catch (e) {
      node = ["throw", `${typeof e}:${e}`];
    }
    const astInput = path.join(process.env.TEST_TMPDIR, "label-program.jsonl");
    writeFileSync(astInput, JSON.stringify(parseSource(program)) + "\n");
    const result = JSON.parse(execFileSync(process.env.COREJS, ["--ast", astInput], { encoding: "utf8" }));
    assert.deepEqual([result.end, result.detail], node);
  }
}
