module

public import CoreJS.Equivalence.OrderedRows
public import CoreJS.Machine.Basic

public section

namespace Debundle.Checker.MachineExchange

open CoreJS

variable {w : World}

/-- A run of two parts is a run of the first and then one of the second. -/
theorem append (fuel : Nat) (pre tail : List LinkedUnit) :
    (Machine.runUnits fuel (pre ++ tail) : M w Unit) =
      (Machine.runUnits fuel pre >>= fun _ => Machine.runUnits fuel tail) :=
  OrderedRows.append (Machine.runUnits fuel) (Machine.execStmt fuel) (fun _ _ => rfl) rfl pre tail

end Debundle.Checker.MachineExchange

end
