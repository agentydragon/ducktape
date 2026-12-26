module

public import Checker.Scope.Check
public import CoreJS.Preserve.Unit
import CoreJS.Preserve.Fuel

public section

/-! What an opaque statement cannot reach stays as it was.

Take a set of regions that contains the realm, the statement's own region and
its captures, and is closed under the references in the current heap. The
statement leaves every other region alone, whatever the host and its callbacks
do. The set is still closed afterwards, so the next statement can use it. -/

namespace Debundle.Checker.MachineUnreached

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {w : World} {visible : Nat → Prop} {r : Nat} {u : LinkedUnit}

/-- The objects and bindings of region `r` are the same. -/
structure Kept (r : Nat) (s t : State w) : Prop where
  cells : ∀ a : Addr, a.region = r → t.cellAt a = s.cellAt a
  objects : ∀ a : Addr, a.region = r → t.objAt a = s.objAt a

/-- The set covers what the statement can name. This does not depend on the heap. -/
structure Covers (visible : Nat → Prop) (u : LinkedUnit) : Prop where
  realm : visible 0
  own : visible (u.id+1)
  captures : ∀ node ∈ (u.env.capture u.stmt.free).nodes, visible node.addr.region
  supported : MachineScope.supported u.stmt

/-- A completed statement keeps every cell and object outside the set, and the
set stays closed. -/
theorem Covers.kept (c : Covers visible u) {fuel : Nat} {s t : State w}
    (closed : CoreJS.Closed visible s) (ran : Machine.runUnits fuel [u] s = .ok () t) :
    CoreJS.Closed visible t ∧ ∀ r, ¬ visible r → Kept r s t := by
  have more := Machine.Suspending.runUnits_le (Nat.le_add_right fuel 2) [u] s
  rw [ran] at more
  have high := (more.resolve_left (by simp)).symm
  have captured : Machine.runUnits (fuel+2) [(u.id, u.stmt, u.env.capture u.stmt.free)] s = .ok () t := by
    rw [← high]
    simp only [Machine.runUnits]
    rw [← MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) c.supported fuel]
  obtain ⟨after, step⟩ := runUnit_kept (u := (u.id, u.stmt, u.env.capture u.stmt.free)) c.realm c.own c.captures closed captured
  exact ⟨after, fun r hidden => ⟨fun a eq => by simpa only [State.cellAt, eq] using congrArg (·.bind (·[a.index]?)) (step.cells r hidden),
    fun a eq => by simpa only [State.objAt, eq] using congrArg (·.bind (·[a.index]?)) (step.heap r hidden)⟩⟩

end Debundle.Checker.MachineUnreached
end
