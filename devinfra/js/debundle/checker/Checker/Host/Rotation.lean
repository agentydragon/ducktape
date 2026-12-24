module

public import Checker.RecordRotation

public section

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior MachineProjection

abbrev step {w : World} (fuel : Nat) (u : LinkedUnit) : M w Flow :=
  CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt)

variable {s : State World.probe} {call : LinkedUnit} {w : World} {n : Nat}

theorem cons (fuel : Nat) (u : LinkedUnit) (tail : List LinkedUnit) (start : State w) :
    Machine.runUnits fuel (u :: tail) start =
      (step fuel u >>= fun _ => Machine.runUnits fuel tail) start := by
  cases u; rfl

open CoreJS.LinkedBehavior.JobObservation

/-- An unsuccessful peer skips all subsequent statements. Compare the
reply after a single region update, keeping any pending jobs in scope. -/
theorem acrossPut {start : State w} {r : Nat}
    (nz : r ≠ 0) (closed : CoreJS.Access [] (Outside r) start)
    (ok : MachinePrivateReset.safe r call) (heap : Array Obj) (cells : Array Binding)
    (roots : CheckpointRoots (Outside r) start)
    (abrupt : (step (n+2) call start).Abrupt) :
    (step (n+2) call (start.put r heap cells)).Abrupt ∧
      ∀ exit obs, Observes (Res.abruptAs (step (n+2) call start)) exit obs ↔
        Observes (Res.abruptAs (step (n+2) call (start.put r heap cells))) exit obs := by
  refine ⟨?_, MachinePrivateReset.observePut nz closed ok n heap cells roots⟩
  have frame := MachinePrivateReset.statementFrame (w := w) nz ok n
  simp only [MachinePrivateReset.safe, Bool.and_eq_true, bne_iff_ne] at ok
  have atRow := frame.framesAt _ (closed.withRegion (call.id+1)) ⟨ok.1.1,trivial⟩
  unfold step at abrupt ⊢
  rw [atRow.inRegion_replace]
  cases h : CoreJS.inRegion call.id (Machine.execStmt (n+2) call.env call.stmt) start <;>
    rw [h] at abrupt <;> exact abrupt

theorem assigned (start : State w) (dest : Addr) (v : Val) :
    ∃ heap cells, start.assign dest v = start.put dest.region heap cells := by
  refine ⟨start.heap[dest.region]?.getD #[],
    (start.cells[dest.region]?.getD #[]).modify dest.index fun b => { b with value := some v }, ?_⟩
  simp only [State.put, State.assign, set!_same rfl]
  rw [modify_eq_set! _ _ _ #[]]

theorem initial (w : World) (d : Display) (s : State World.probe) (r : Nat) :
    CheckpointRoots (Outside r) (linkState w d s) := by
  constructor <;> simp [linkState]

end Debundle.Checker.HostRotation

end
