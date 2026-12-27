module

public import Checker.Statement.Checkpoint
public import Checker.Ordered.Execution
public import Checker.Compare.Product
import CoreJS.Equivalence.StateMatch
import CoreJS.Modules.EntryExports

public section

/-! The comparison of two orders, for whole linked programs. -/

namespace Debundle.Checker.Relational

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine.Suspending OrderedMachine

variable {worlds : World → Prop} {p q : Program}

/-- Two programs that end startup in the same way, before the first queued job
runs: with the same result, output, memory and job queue. One runs forever only
if the other does. Their entries export the same cells. -/
structure Certified (worlds : World → Prop) (p q : Program) : Prop where
  exported : SameExports p q
  before : ∀ w, worlds w → ∀ d r, StartupEnds w d p r ↔ StartupEnds w d q r

/-- The queued jobs run from the same state, so whole runs end in the same way too. -/
theorem Certified.runs {w : World} (same : Certified worlds p q) (hw : worlds w) (d : Display) (r : Res w Unit) :
    Machine.Suspending.Ends w d p r ↔ Machine.Suspending.Ends w d q r :=
  ⟨MachineCheckpoint.transfer fun r => (same.before w hw d r).mp, MachineCheckpoint.transfer fun r => (same.before w hw d r).mpr⟩

theorem Certified.mono {ws : World → Prop} (same : Certified worlds p q) (sub : ∀ w, ws w → worlds w) :
    Certified ws p q :=
  ⟨same.exported, fun w hw => same.before w (sub w hw)⟩

/-- A program that is not split has only its exports to check. Initialization
resolves them once; this constructor consumes that self-match proof. -/
theorem Certified.unchanged (link : CheckedLink p World.probe [])
    (resolved : exportsMatchFrom link link = true) : Certified worlds p p :=
  ⟨(⟨link, link⟩ : CheckedProbePair p p).sameExports resolved, fun _ _ _ _ => .rfl⟩

/-- Compare a program with one that runs the same statements in another
order. The flag says whether the result relies on a host promise. -/
def certify (ps : List HostPromise) (pair : CheckedProbePair p q) :
    Except Refusal ((used : Bool) × PLift (Certified (Domain ps used) p q)) := do
  let rows := scheduleRows pair
  let refuse {α : Type} (reason : String) : Except Refusal α := throw { why := .scope reason }
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready | refuse "linking leaves different memory"
  if exported : exportsMatchFrom pair.before pair.after = true then
    let ⟨used, ⟨same⟩⟩ ← compare ps pair.before.ready rows.before.units rows.after.units
    return ⟨used, ⟨pair.sameExports exported, fun w hw d r => by
      have root : (linkState w d pair.before.ready).region = 0 := pair.before.ready_root
      have active (us : List LinkedUnit) : SameEnd us (us.filter fun u => !u.stmt.inert) (linkState w d pair.before.ready) :=
        .of_eventually 2 fun n le => by
          obtain ⟨m, rfl⟩ : ∃ m, n = m+2 := ⟨n-2, by omega⟩
          exact filter_inert m us _ root
      have middle := same w hw d r
      rw [← rows.before.active_eq, ← rows.after.active_eq] at middle
      have all := ((active (unitsOf pair.before.linked)) r).trans (middle.trans ((active (unitsOf pair.after.linked)) r).symm)
      simpa only [StartupEnds, UnitsEnd, beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← ready]
        using all⟩⟩
  else
    let exports (program : Program) (linked) := EntryExports.resolve program.entry linked
    throw { why := .exports <| match exports p pair.before.linked, exports q pair.after.linked with
      | .ok a, .ok b => EntryExports.mismatch a b
      | .error why, _ | _, .error why => why }

end Debundle.Checker.Relational
end
