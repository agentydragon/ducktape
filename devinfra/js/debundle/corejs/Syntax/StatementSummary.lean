module

public import SplitPlan.Bundle
public import CoreJS.Modules.ProgramLink

@[expose] public section

namespace CoreJS

/-- Planner reads and definitions for one executable row, with the public
names attached to its declaration. -/
def OrderPreservingSplit.summarizeStmt (exports : List ESTree.ExportBinding) (stmt : Stmt) : SplitPlan.UnitSummary :=
  let defs := stmt.bindings.map Prod.fst
  { src := "", defs, eager := stmt.free.filter fun name => !defs.contains name,
    exports := (exports.filter fun binding => defs.contains binding.localName).map fun binding =>
      (binding.publicName, some binding.localName),
    effect := true }

end CoreJS

end
