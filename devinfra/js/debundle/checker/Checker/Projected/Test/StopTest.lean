module

import Checker.PreviewReceipt
import Checker.Projected.Stop
import Checker.Schedule

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def program (moved : Bool) (publicName : Name := "tag") : Program :=
  let stop := (0, Stmt.throw (.num 17))
  let write := (1, Stmt.decl .const "tag" (.str "y"))
  ⟨"entry", [⟨"entry", [], if moved then [write, stop] else [stop, write], [(publicName,"tag")]⟩]⟩

public def main : IO Unit := do
  -- The engine may resolve an import that the model cannot. Only a throw
  -- makes the following statements unreachable.
  let scope : Env := ⟨[], .undef, none⟩
  let unresolved := Stmt.expr (.prim (.unresolvedImport none "pkg") [])
  if (HostRotation.terminal? [(0, unresolved, scope)]).isSome then
    throw (IO.userError "treated an unresolved import as the end of the module")
  let pair ← IO.ofExcept (checkProbePair (program false) (program true))
  let .exchanged _ (some _) plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected ordinary linked fallback with exact refusal")
  let .observation _ := plan.evidence | throw (IO.userError "missing saved stop observation")
  let .observation _ _ _ steps := plan | throw (IO.userError "expected unproved script")
  unless steps.materialize == some [0] && plan.checkedFor?.isNone do
    throw (IO.userError "expected one exchange without a family")

  let layout : CheckedSchedule [] (program false) (program true) :=
    ⟨pair, .behavioral plan⟩
  let some proof := layout.preview? | throw (IO.userError "missing projected machine equivalence")
  if proof.family?.isSome then throw (IO.userError "stop supplied deployment checkpoints")
  let .isTrue level := decEq layout.proof.strength .upToStop | throw (IO.userError "wrong preview level")
  have _allWorlds : SameExports (program false) (program true) ∧
      Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds []) (program false) (program true) :=
    ⟨plan.exports, by rw [← level]; exact proof.agreement⟩
  -- A full-state receipt would be wrong even at the budget of the stop proof.
  let exports ← IO.ofExcept (EntryExports.resolve (program false).entry pair.before.linked)
  let some tag := exports.lookup "tag" | throw (IO.userError "missing exported tag cell")
  let run := Machine.runProgram World.probe [] 4
  match l : run (program false), r : run (program true) with
  | .throw _ s, .throw _ t =>
    if different : s.cellAt tag ≠ t.cellAt tag then
      have _noExact : ¬ Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds [])
          (program false) (program true) := by
        intro exact
        have eq := exact World.probe (by simp [HostPromise.Worlds]) [] 4
        change run (program false) = run (program true) at eq
        rw [l, r] at eq
        exact different (congrArg (·.cellAt tag) (Res.throw.inj eq).2)
      pure ()
    else throw (IO.userError "expected different stopped bindings")
  | _, _ => throw (IO.userError "expected both machine runs to throw")
  let normal : Program := ⟨"entry", [⟨"entry", [], [(1, .decl .const "tag" (.str "y"))], [("tag","tag")]⟩]⟩
  for (p,q) in [(normal, program true), (program false, normal)] do
    let other ← IO.ofExcept (checkProbePair p q)
    let .isTrue _ := (inferInstance : Decidable (exportsMatchFrom other.before other.after = true))
      | throw (IO.userError "normal control changed the exported cell")
    if (checkLinkedMove [] other true).isOk then
      throw (IO.userError "accepted a normally completing side as a throwing one")
  let changed ← IO.ofExcept (checkProbePair (program false) (program true "other"))
  if exportsMatchFrom changed.before changed.after || (checkLinkedMove [] changed true).isOk then
    throw (IO.userError "accepted a changed public name despite the common throw")
