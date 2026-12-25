module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.RegionLocal

public section

namespace Debundle.Checker.MachineReduction

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World} {s t : State w} {peer : Nat}

/-- A local peer can replace its region. This also permits entering the
other allocation region, which changes neither store. -/
structure Stable {v : World} (peer : Nat) (s : State w) (t : State v) : Prop where
  cells : ∀ a : Addr, a.region ≠ peer+1 → t.cellAt a = s.cellAt a
  heap : ∀ a : Addr, a.region ≠ peer+1 → t.objAt a = s.objAt a

/-- Replace one statement with a local action at the reached prefix.
The action holds on every state that agrees outside the peer's region. -/
structure Reduction (peer : Nat) (s : State w) (n : Nat) (u : LinkedUnit) where
  action : M w Flow
  frame : Local (u.id+1) (fun c => c.region ≠ peer+1) action
  same : ∀ t : State w, Stable peer s t → Machine.execStmt (n+8) u.env u.stmt t = action t

end Debundle.Checker.MachineReduction

end
