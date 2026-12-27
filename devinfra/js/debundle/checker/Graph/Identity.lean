module

public import Checker.Graph.UnitIdentity
public import CoreJS.Syntax.Basic

public section

namespace Debundle.Checker

/-- Convert CoreJS's flattened IDs into file-local source-unit ordinals,
checking the graph offset and the file's upper bound in one place. -/
def graphUnitsToFileOrdinals (base : GraphUnitId) (unitCount : Nat)
    (body : List (Nat × CoreJS.Stmt)) : Except String (List (FileUnitOrdinal × CoreJS.Stmt)) := do
  body.mapM fun (id, stmt) => do
    let some ordinal := GraphUnitId.localOrdinal (GraphUnitId.ofNat id) base unitCount
      | throw s!"graph unit {id} is outside module base {base.toNat} and its {unitCount} source units"
    return (ordinal, stmt)

end Debundle.Checker

end
