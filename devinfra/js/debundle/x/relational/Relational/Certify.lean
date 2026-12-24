module

public import Relational.Product
public import Checker.Ordered.Placement
import EsmSplit.CoreJS.Equivalence.StateMatch

public section

/-! The comparison of two orders, for whole linked programs. -/

namespace Debundle.Relational

open CoreJS CoreJS.LinkedBehavior Debundle.Checker OrderedMachine

variable {p q : Program}

/-- Equal results in every outcome, state and fuel, and the same exports. -/
structure Certified (worlds : World → Prop) (p q : Program) : Prop where
  runs : Machine.Suspending.Equivalent .allOutcomes worlds p q
  exported : SameExports p q

/-- Compare a program with one that runs the same statements in another
order. The flag says whether the result relies on a host promise. -/
def certify (ps : List HostPromise) (pair : CheckedProbePair p q) :
    Except Refusal ((used : Bool) × PLift (Certified (Domain ps used) p q)) := do
  let rows := scheduleRows pair
  let refuse (reason : String) : Refusal := { why := .scope reason }
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready | throw (refuse "changed link state")
  let ⟨boundary⟩ ← (checkLinkBoundary pair rows).mapError (refuse ·.reason)
  if start : sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true then
    let ⟨used, ⟨same⟩⟩ ← compare ps pair.before.ready rows.before.units rows.after.units
    return ⟨used, ⟨by
      refine ⟨fun w hw d fuel => MachineCheckpoint.transfer ?_, boundary.2.2⟩
      have root : (linkState w d pair.before.ready).region = 0 := boundary.2.1
      simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← ready]
      refine runUnits_from_two boundary.1 (fun n => ?_) fuel (fun _ => start)
      rw [filter_inert n (unitsOf pair.before.linked) _ root, filter_inert n (unitsOf pair.after.linked) _ root]
      have := same w hw d n
      rwa [← rows.before.active_eq, ← rows.after.active_eq] at this⟩⟩
  else throw (refuse "different first machine step")

end Debundle.Relational
end
