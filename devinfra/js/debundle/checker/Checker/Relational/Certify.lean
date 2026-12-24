module

public import Checker.Machine.Checkpoint
public import Checker.Ordered.Execution
public import Checker.Relational.Product
import EsmSplit.CoreJS.Equivalence.StateMatch
import EsmSplit.CoreJS.Modules.EntryExports

public section

/-! The comparison of two orders, for whole linked programs. -/

namespace Debundle.Checker.Relational

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {worlds : World → Prop} {p q : Program}

/-- Two programs that end startup in the same way at every fuel, before the
first queued job runs: with the same result, output, memory and job queue. Their
entries export the same cells. -/
structure Certified (worlds : World → Prop) (p q : Program) : Prop where
  exported : SameExports p q
  before : ∀ w, worlds w → ∀ d fuel, beforeJobs w d fuel p = beforeJobs w d fuel q

/-- The queued jobs run from the same state, so whole runs are equal too. -/
theorem Certified.runs {w : World} (same : Certified worlds p q) (hw : worlds w) (d : Display) (fuel : Nat) :
    Machine.runProgram w d fuel p = Machine.runProgram w d fuel q :=
  MachineCheckpoint.transfer (same.before w hw d fuel)

theorem Certified.mono {ws : World → Prop} (same : Certified worlds p q) (sub : ∀ w, ws w → worlds w) :
    Certified ws p q :=
  ⟨same.exported, fun w hw => same.before w (sub w hw)⟩

/-- A program that is not split has only its exports to check. -/
def Certified.unchanged (link : CheckedLink p World.probe []) :
    Except String (PLift (Certified worlds p p)) := do
  if resolved : exportsMatchFrom link link = true then
    return ⟨(⟨link, link⟩ : CheckedProbePair p p).sameExports resolved, fun _ _ _ _ => rfl⟩
  else throw "unresolved entry exports"

/-- Compare a program with one that runs the same statements in another
order. The flag says whether the result relies on a host promise. -/
def certify (ps : List HostPromise) (pair : CheckedProbePair p q) :
    Except Refusal ((used : Bool) × PLift (Certified (Domain ps used) p q)) := do
  let rows := scheduleRows pair
  let refuse {α : Type} (reason : String) : Except Refusal α := throw { why := .scope reason }
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready | refuse "linking leaves different memory"
  if empty : rows.before.full.isEmpty = rows.after.full.isEmpty then
    if exported : exportsMatchFrom pair.before pair.after = true then
      if start : linkedStart pair = true then
        let ⟨used, ⟨same⟩⟩ ← compare ps pair.before.ready rows.before.units rows.after.units
        return ⟨used, ⟨pair.sameExports exported, fun w hw d fuel => by
          simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← ready]
          have full : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty := by
            rwa [rows.before.all_eq, rows.after.all_eq]
          have root : (linkState w d pair.before.ready).region = 0 := pair.before.ready_root
          have higher (n : Nat) : Machine.runUnits (n+2) (unitsOf pair.before.linked) (linkState w d pair.before.ready) =
              Machine.runUnits (n+2) (unitsOf pair.after.linked) (linkState w d pair.before.ready) := by
            rw [filter_inert n (unitsOf pair.before.linked) _ root, filter_inert n (unitsOf pair.after.linked) _ root]
            have := same w hw d n
            rwa [← rows.before.active_eq, ← rows.after.active_eq] at this
          rcases Bool.or_eq_true_iff.mp start with alike | short
          · exact runUnits_from_two full higher fuel fun _ => alike
          · obtain ⟨l, r⟩ := Bool.and_eq_true_iff.mp short
            obtain ⟨⟨left⟩, _⟩ := Option.isSome_iff_exists.mp l
            obtain ⟨⟨right⟩, _⟩ := Option.isSome_iff_exists.mp r
            by_cases one : fuel = 1
            · rw [one, left w d, ready, right w d]
            · exact runUnits_from_two full higher fuel fun h => (one h).elim⟩⟩
      else refuse "different first machine step"
    else
      let exports (program : Program) (linked) := EntryExports.resolve program.entry linked
      throw { why := .exports <| match exports p pair.before.linked, exports q pair.after.linked with
        | .ok a, .ok b => EntryExports.mismatch a b
        | .error why, _ | _, .error why => why }
  else refuse "only one of them runs any statements"

end Debundle.Checker.Relational
end
