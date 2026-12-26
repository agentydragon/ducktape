module

public import CoreJS.Preserve.Unit

public section

/-! What an opaque statement cannot reach stays as it was.

Take a set of regions that contains the realm, the statement's own region and
its captures, and is closed under the references in the current heap. The
statement leaves every other region alone, whatever the host and its callbacks
do. The set is still closed afterwards, so the next statement can use it. -/

namespace Debundle.Checker.MachineUnreached

open CoreJS CoreJS.Machine

variable {w : World} {visible : Nat → Prop} {r : Nat} {u : LinkedUnit}

/-- The objects and bindings of region `r` are the same. -/
structure Kept (r : Nat) (s t : State w) : Prop where
  cells : ∀ a : Addr, a.region = r → t.cellAt a = s.cellAt a
  objects : ∀ a : Addr, a.region = r → t.objAt a = s.objAt a

/-- The set covers what the statement can name. This does not depend on the heap. -/
structure Covers (visible : Nat → Prop) (u : LinkedUnit) : Prop where
  realm : visible 0
  own : visible (u.id+1)
  captures : ∀ node ∈ u.env.nodes, visible node.addr.region

/-- A completed statement keeps every cell and object outside the set, and the
set stays closed. -/
theorem Covers.kept (c : Covers visible u) {fuel : Nat} {s t : State w}
    (closed : CoreJS.Closed visible s) (ran : Machine.runUnits fuel [u] s = .ok () t) :
    CoreJS.Closed visible t ∧ ∀ r, ¬ visible r → Kept r s t := by
  obtain ⟨after, step⟩ := runUnit_kept c.realm c.own c.captures closed ran
  exact ⟨after, fun r hidden => ⟨fun a eq => by simpa only [State.cellAt, eq] using congrArg (·.bind (·[a.index]?)) (step.cells r hidden),
    fun a eq => by simpa only [State.objAt, eq] using congrArg (·.bind (·[a.index]?)) (step.heap r hidden)⟩⟩

end Debundle.Checker.MachineUnreached
end
