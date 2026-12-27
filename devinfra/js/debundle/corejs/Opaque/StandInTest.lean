module

import CoreJS.Opaque.StandIn
import ESTree.StandInSummary
import NativeJS.Input

public section

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def summarize (source : String) : Except String ESTree.StandInSummary.Summary := do
  let parsed ← NativeJS.resolveSource source
  ESTree.StandInSummary.summarize parsed.program parsed.writtenImports.toList

private def source := r#"import { helper as h, unused } from "./helper.js";
import base from "./base.js";
const table = { h };
let count = 0;
var legacy;
for (var loopVar = 0; loopVar < 1; loopVar++) {}
class Widget extends base {}
function make(a, b = 1, ...rest) { count++; return h(a); }
export function exported(parameter) { return parameter; }
async function load() { return import("./lazy.js"); }
export { table as rows, Widget, make };
export default function render() {}
"#

def main : IO Unit := do
  let summary ← IO.ofExcept (summarize source)
  require (summary.sourceText == source) "source changed"
  require (summary.dependent && summary.dynamicImports == ["./lazy.js"]) "dynamic imports differ"
  let requests ← IO.ofExcept (summarize r#"
    function load(path) {
      import.meta.require("./relative.js");
      import.meta.require(path);
      import.meta.require?.("/optional.js");
      return import.meta.require("/app/part.mjs");
    }
  "#)
  require (requests.dependent && requests.absoluteRequires == ["/app/part.mjs"])
    "expected only the direct literal absolute require"
  require summary.writtenImports.isEmpty "unexpected import write"
  let build := fun s => StandIn.ofSummary "lib/vendor.js" s 7
  let m ← IO.ofExcept (build summary)
  require (m.imports == [⟨"lib/helper.js", [{ imported := "helper", localName := "h" },
    { imported := "unused", localName := "unused" }]⟩,
    ⟨"lib/base.js", [{ imported := "default", localName := "base" }]⟩]) "imports differ"
  require (m.exports == [{ publicName := "exported", localName := "exported" },
    { publicName := "rows", localName := "table" }, { publicName := "Widget", localName := "Widget" },
    { publicName := "make", localName := "make" }, { publicName := "default", localName := "render" }]) "exports differ"
  let [(7, .opaque 7 decls funs free .world)] := m.body | throw (IO.userError "expected one opaque world unit")
  require (decls == [("table", .const), ("count", .let_), ("legacy", .var), ("loopVar", .var),
    ("Widget", .let_)]) "declarations differ"
  require (funs == [("make", 1, .ordinary true), ("exported", 1, .ordinary true),
    ("load", 0, .asyncFn), ("render", 0, .ordinary true)]) "hoisted functions differ"
  require (free == ["base", "h"]) "captures differ"

  let generators ← IO.ofExcept (summarize "function* g(a) {} async function* h() {}" >>= build)
  let [(_, .opaque _ _ hoists _ _)] := generators.body | throw (IO.userError "expected generator stand-in")
  require (hoists == [("g", 1, .generator false), ("h", 0, .generator true)]) "generator hoists differ"

  require (build {summary with exports := [{ publicName := "x", localName := "missing" }]} matches .error _)
    "accepted an export of a missing binding"
  let written ← IO.ofExcept (summarize r#"import { x } from "./x.js"; x = 1;"#)
  require (written.writtenImports == ["x"]) "missing import write"
  require (build written matches .error _) "accepted an assignment to an import"
  for unsupported in ["export default 1;", r#"export * from "./x.js";"#] do
    let parsed ← IO.ofExcept (NativeJS.resolveSource unsupported)
    require (ESTree.StandInSummary.summarize parsed.program parsed.writtenImports.toList matches .error _)
      s!"accepted unsupported stand-in: {unsupported}"

end
