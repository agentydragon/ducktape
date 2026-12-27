module

import CoreJS.Modules.LinkedInputCensus
import NativeJS.Input

public section

open Lean CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

def main : IO Unit := do
  let parsed ← IO.ofExcept (NativeJS.resolveSource
    "const tag = x => x; if (true) { tag`site`; } while (false) { break; }")
  let report ← IO.ofExcept (LinkedInputCensus.decisionsCensus "fixtures/entry.mjs" parsed.program)
  let file ← IO.ofExcept (report.getObjVal? "file" >>= Json.getStr?)
  let decisions ← IO.ofExcept (report.getObjVal? "decisions" >>= Json.getArr?)
  require (file == "fixtures/entry.mjs") "decision report lost its source file identity"
  require (decisions.size == 3) s!"decision report omitted a source unit: {report.compress}"
  let syntaxUnit ← IO.ofExcept (decisions[1]!.getObjVal? "unit" >>= Json.getNat?)
  let syntaxDecision ← IO.ofExcept (decisions[1]!.getObjVal? "decision" >>= Json.getStr?)
  let syntaxReason ← IO.ofExcept (decisions[1]!.getObjVal? "reason" >>= Json.getStr?)
  require (syntaxUnit == 1 && syntaxDecision == "unsupported_syntax" && syntaxReason == "template sites")
    s!"syntax fallback reason or identity was lost: {decisions[1]!.compress}"
  let retainedUnit ← IO.ofExcept (decisions[2]!.getObjVal? "unit" >>= Json.getNat?)
  let retainedDecision ← IO.ofExcept (decisions[2]!.getObjVal? "decision" >>= Json.getStr?)
  let retainedReason ← IO.ofExcept (decisions[2]!.getObjVal? "reason" >>= Json.getStr?)
  require (retainedUnit == 2 && retainedDecision == "deliberately_retained" &&
      retainedReason == "opaque retention selected by the lowering policy")
    s!"policy fallback reason or identity was lost: {decisions[2]!.compress}"
  let legacy ← IO.ofExcept (LinkedInputCensus.concreteCensus parsed.program)
  require (!(legacy.getObjVal? "file").isOk && (legacy.getObjVal? "lowering_refusals").isOk)
    "legacy census JSON changed when decision reporting was added"

end
