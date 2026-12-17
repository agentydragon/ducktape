module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.Scope

public section

/-! Compare captured schedules after linking. Only the step from a
captured unit to its original scope needs evaluator agreement. -/

namespace CoreJS.LinkedBehavior

theorem runUnits_capture (fuel : Nat) (us : List LinkedUnit) :
    (runUnits fuel (captureUnits us) : M w Unit) = runUnits fuel us := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [captureUnits, List.map_cons, runUnits, runUnit] at ih ⊢
    rw [capture_faithful fuel env stmt stmt.free (fun _ h => h), ih]

/-- Once the two real links agree on the hoisted state and the ordered captured
units, every bounded run agrees, including for unknown host behavior. -/
theorem run_eq_of_ordered_links {source candidate : Program} {w : World} (fuel : Nat)
    (sourceLink : CheckedLink source w display) (candidateLink : CheckedLink candidate w display)
    (ready : sourceLink.ready = candidateLink.ready)
    (schedule :
      captureUnits (unitsOf sourceLink.linked) = captureUnits (unitsOf candidateLink.linked)) :
    runProgram w display fuel source = runProgram w display fuel candidate := by
  rw [run_after_link fuel sourceLink, run_after_link fuel candidateLink, ready, ←
    runUnits_capture fuel (unitsOf sourceLink.linked), schedule, runUnits_capture]

end CoreJS.LinkedBehavior

namespace CoreJS

/-- Matching free bindings give the same captured schedule. Restoring
each original environment preserves the complete result at this fuel. -/
theorem runUnits_same (n : Nat) {us us' : List LinkedUnit} (h : SameUnits us us') :
    (runUnits n us : M W Unit) = runUnits n us' := by
  rw [← LinkedBehavior.runUnits_capture n us, OrderedRegion.sameUnits_capture h, LinkedBehavior.runUnits_capture]

end CoreJS
