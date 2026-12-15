module

public import EsmSplit.CoreJS.SuspendingEquivalence

public section

namespace CoreJS.Machine.Suspending.Tests

open LinkedBehavior
open LinkedBehavior.JobObservation (snapshot)

-- These programs allocate only in statement regions.
attribute [local cbv_opaque] builtins
attribute [local cbv_eval] List.mergeSort_singleton List.mergeSort_pair

def single (pad : Bool) := Program.single [.expr (if pad then .seq .undef .undef else .undef)]

private def linked (p : Program) := p.modules.map fun m => (m, { vars := [], this := .undef : Env })

private theorem single_link (w : World) (d : Display) (pad : Bool) :
    link (single pad) (initialState w (single pad).regions d) =
      .ok (linked (single pad)) (initialState w 1 d) := by
  cases pad <;> cbv

/-- The same final state does not imply the same number of machine steps.
The short statement finishes in four ticks. -/
theorem different_bounds :
    Equivalent .upToStop (fun _ => True) (single false) (single true) ∧
      ¬ Equivalent .allOutcomes (fun _ => True) (single false) (single true) := by
  have fast (w : World) (d : Display) : runProgram true w d 4 (single false) = .ok () (initialState w 1 d) := by
    simp only [runProgram, M.bind_apply, single_link]
    rfl
  have slow (w : World) (d : Display) : runProgram true w d 7 (single true) = .ok () (initialState w 1 d) := by
    simp only [runProgram, M.bind_apply, single_link]
    rfl
  constructor
  · apply Equivalent.of_offset (k := 7)
    intro w _ d n
    rw [fuel_mono (fast w d) (by simp) (show 4 ≤ n + 7 by omega),
      fuel_mono (slow w d) (by simp) (show 7 ≤ n + 7 by omega)]
  · intro same
    have atFour := same World.probe trivial [] 4
    have exhausted : runProgram true World.probe [] 4 (single true) = .fuel := by
      simp only [runProgram, M.bind_apply, single_link]
      rfl
    rw [fast, exhausted] at atFour
    contradiction

def stopped (log : Bool) :=
  Program.single [.expr (if log then .prim .log [] else .undef), .expr (.var "missing")]

private def stoppedState (w : World) (d : Display) (log : Bool) : State w :=
  { initialState w 2 d with region := 2, out := if log then #[" ".intercalate []] else #[] }

private theorem stopped_run (w : World) (d : Display) (log : Bool) :
    Ends w d (stopped log) (.throw (.error .reference "missing is not defined") (stoppedState w d log)) := by
  refine ⟨8, ?_, by simp⟩
  have linkedStop : link (stopped log) (initialState w (stopped log).regions d) =
      .ok (linked (stopped log)) (initialState w 2 d) := by cases log <;> cbv
  simp only [runProgram, M.bind_apply, linkedStop]
  cases log <;> rfl

/-- Both programs hit a reference error, but only one wrote to the log.
The endings relation alone cannot justify an up-to-stop claim. -/
theorem different_stops :
    Equivalent .endings (fun _ => True) (stopped false) (stopped true) ∧
      ¬ Equivalent .upToStop (fun _ => True) (stopped false) (stopped true) := by
  constructor
  · constructor
    · intro w _ d final
      exact iff_of_false (fun hit => by cases (stopped_run w d false).unique hit)
        (fun hit => by cases (stopped_run w d true).unique hit)
    · intro v w _ d obs
      rw [reaches_iff (stopped_run w d false), reaches_iff (stopped_run w d true)]
      simp [JobObservation.Observes, Val.engineError]
  · intro same
    have seen (log : Bool) : Reaches World.probe [] (stopped log) .stop
        (snapshot (stoppedState World.probe [] log) (.error .reference "missing is not defined")) :=
      (reaches_iff (stopped_run _ _ _)).mpr ⟨rfl, rfl⟩
    have out := congrArg JobObservation.Snapshot.out
      ((same.2 .stop).snapshots trivial (seen false) (seen true))
    change (#[] : Array String) = #[" ".intercalate []] at out
    contradiction

end CoreJS.Machine.Suspending.Tests

end
