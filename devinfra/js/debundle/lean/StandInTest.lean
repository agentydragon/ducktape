module

import EsmSplit.CoreJS.StandIn
import EsmSplit.ESTree.StandInSummary

public section

open Lean (Json)
open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def summary (exports writtenImports : String) : Json :=
  match Json.parse s!"\{
    \"imports\": [\{\"type\": \"ImportDeclaration\",
      \"source\": \{\"type\": \"Literal\", \"value\": \"./helper.js\"},
      \"specifiers\": [\{\"type\": \"ImportSpecifier\",
        \"imported\": \{\"type\": \"Identifier\", \"name\": \"helper\"},
        \"local\": \{\"type\": \"Identifier\", \"name\": \"h\"}}],
      \"attributes\": []}],
    \"exports\": {exports},
    \"decls\": [[\"table\", \"const\"], [\"count\", \"let\"], [\"legacy\", \"var\"]],
    \"funs\": [\{\"name\": \"make\", \"length\": 1, \"kind\": \"ordinary\"},
      \{\"name\": \"load\", \"length\": 0, \"kind\": \"async\"}],
    \"free\": [\"h\"],
    \"writtenImports\": {writtenImports},
    \"sourceText\": \"\", \"dynamicImports\": [], \"dependent\": false}" with
  | .ok j => j
  | .error why => panic! why

private def decode (name : String) (j : Json) (id : Nat) : Except String Module := do
  StandIn.ofSummary name (← ESTree.StandInSummary.Summary.fromAcorn name j) id

def main : IO Unit := do
  let m ← IO.ofExcept (decode "lib/vendor.js" (summary "[[\"rows\", \"table\"], [\"make\", \"make\"]]" "[]") 7)
  require (m.imports == [⟨"lib/helper.js", [("helper", "h")]⟩]) "imports differ"
  require (m.exports == [("rows", "table"), ("make", "make")]) "exports differ"
  let [(7, .opaque 7 decls funs free .world)] := m.body | throw (IO.userError "expected one opaque world unit")
  require (decls == [("table", .const), ("count", .let_), ("legacy", .var)]) "declarations differ"
  require (funs == [("make", 1, .ordinary true), ("load", 0, .asyncFn)]) "hoisted functions differ"
  require (free == ["h"]) "captures differ"
  -- An export must name a binding of the module.
  require (decode "lib/vendor.js" (summary "[[\"x\", \"missing\"]]" "[]") 7 matches .error _)
    "accepted an export of a missing binding"
  require (decode "lib/vendor.js" (summary "[]" "[\"h\"]") 7 matches .error _)
    "accepted an assignment to an import"

end
