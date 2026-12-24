module

public import Checker.Machine.Scope.Check
public import EsmSplit.CoreJS.Footprint.Reachability
public import EsmSplit.CoreJS.Machine.MachineCallIsolation
import EsmSplit.CoreJS.SuspendingFuel

public section

/-! What an opaque statement cannot reach stays as it was.

Take a set of regions that contains the realm, the statement's own region and
its captures, and is closed under the references in the current heap. The
statement leaves every other region alone, whatever the host and its callbacks
do. The set is still closed afterwards, so the next statement can use it. -/

namespace Debundle.Checker.MachineUnreached

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {w : World} {visible : Nat → Prop} {r : Nat} {u : LinkedUnit}

/-- What a statement that cannot reach a region leaves there: its cells *and*
objects. Other regions, the host, and the job queue may change. -/
structure Kept (r : Nat) (s : State w) (t : State w') : Prop where
  cells : ∀ a : Addr, a.region = r → t.cellAt a = s.cellAt a
  objects : ∀ a : Addr, a.region = r → t.objAt a = s.objAt a

@[expose] def Reached (visible : Nat → Prop) (node : HeapNode) : Prop := visible node.addr.region

/-- The set covers what the statement can name. This does not depend on the heap. -/
structure Covers (visible : Nat → Prop) (u : LinkedUnit) : Prop where
  realm : visible 0
  own : visible (u.id+1)
  captures : ∀ node ∈ (u.env.capture u.stmt.free).nodes, visible node.addr.region
  supported : MachineScope.supported u.stmt

theorem away (hidden : ¬ visible r) : Away r (fun _ => False) (Reached visible) :=
  ⟨fun _ reached eq => hidden (eq ▸ reached), fun _ _ h => h⟩

theorem Covers.runs (c : Covers visible u) (hidden : ¬ visible r) : Runs visible r (u.id+1) :=
  ⟨fun eq => hidden (eq ▸ c.own), c.own⟩

/-- The statement, however it ends, neither reads nor changes a region outside the set. -/
theorem Covers.frame (c : Covers visible u) (hidden : ¬ visible r) (n : Nat) (w : World) :
    ReachFrame visible r (fun _ => False) [] (Reached visible) (FlowSafe (Reached visible))
      (Machine.execStmt (n+2) u.env u.stmt : M w Flow) := by
  have frames := machineFrames (W := w) (G := visible) (n+2) (away hidden)
    (fun _ h => h.2) (fun _ h => h.2) (fun _ => c.realm)
  have frame := (frames.execute [] (by simp) (.stmt (u.env.capture u.stmt.free) u.stmt, [])
    ⟨c.captures, savedRoots_nil⟩).bind fun _ safe => safe.flow_frame
  change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) (u.env.capture u.stmt.free) u.stmt : M w Flow) at frame
  rwa [MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) c.supported n] at frame

/-- A completed statement keeps every cell and object outside the set, and the
set stays closed. -/
theorem Covers.kept (c : Covers visible u) {fuel : Nat} {s t : State w}
    (closed : Access [] (Reached visible) s) (ran : Machine.runUnits fuel [u] s = .ok () t)
    (hidden : ¬ visible r) : Kept r s t ∧ Access [] (Reached visible) t := by
  have more := Machine.Suspending.runUnits_le (Nat.le_add_right fuel 2) [u] s
  rw [ran] at more
  have high := (more.resolve_left (by simp)).symm
  obtain ⟨_, _, first, rest⟩ := bind_ok high
  cases rest
  obtain ⟨mid, done, rfl⟩ := inRegion_ok_state first
  have frame := c.frame hidden fuel w
  have start := closed.withRegion (u.id+1)
  have same := frame.preserves _ start (c.runs hidden)
  have graph := frame.accessible _ start (c.runs hidden)
  rw [done] at same graph
  change Preserves r _ _ mid at same
  refine ⟨⟨fun a eq => ?_, fun a eq => ?_⟩, graph.2.withRegion _⟩
  · change mid.cellAt a = s.cellAt a
    simp only [State.cellAt, eq, same.cells]
  · change mid.objAt a = s.objAt a
    simp only [State.objAt, eq, same.heap]

end Debundle.Checker.MachineUnreached
end
