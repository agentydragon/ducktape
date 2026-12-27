module

import SplitPlan.ModuleOrder

public section

open SplitPlan

private def imports : String → List String
  | "entry.mjs" => ["first.mjs", "second.mjs"]
  | "first.mjs" => ["entry.mjs"]
  | _ => []

def main : IO Unit := do
  let state := visitImports imports 8 "entry.mjs" {}
  unless state.entered == ["second.mjs", "first.mjs", "entry.mjs"] &&
      state.postorder == ["first.mjs", "second.mjs", "entry.mjs"] do
    throw (IO.userError "import discovery and postorder were confused across a cycle")

end
