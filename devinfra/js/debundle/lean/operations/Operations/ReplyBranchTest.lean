module

import Operations.Schedule

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Both replies follow the same reentrant write. Only the reply controls
whether the suffix reads the imported binding. -/
private def host (useLive : Bool) : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle k] false, none => (.call (.handle k) (.prim .undef) [], some k)
    | .value (.prim (.num 7)), some k => (.done (.prim (.bool useLive)), some k)
    | _, st => (.unknown "unexpected registration step", st)

private def provider : List (Nat × Stmt) :=
  [(0, .decl .let_ "live" (.bool false)), (1, .decl .const "snapshot" (.var "live")),
   (2, .funDecl (.mk (.fixed "write") .normal false []
     [.expr (.assign (.var "live") (.bool true)), .ret (.num 7)]))]

private def entry : List (Nat × Stmt) :=
  [(3, .decl .const "reply" (.call (.host "register") [.var "write"])),
   (4, .decl .const "result" (.cond (.var "reply") (.var "live") (.bool false)))]

private def source : Program :=
  ⟨"entry", [⟨"entry", [], provider ++ entry, [("result", "result")]⟩]⟩

/-- The mutation changes just one import. The provider's write still
targets its own live cell, and both versions export the same result cell. -/
private def split (binding : String) : Program :=
  ⟨"entry", [
    ⟨"provider", [], provider, [("write", "write"), ("live", "live"), ("snapshot", "snapshot")]⟩,
    ⟨"entry", [⟨"provider", [("write", "write"), (binding, "live")]⟩], entry, [("result", "result")]⟩]⟩

private def resultOf {w : World} (cell : Addr) : Res w Unit → Option Bool
  | .ok () t =>
    match readCell cell t with
    | .ok (.bool b) _ => some b
    | _ => none
  | _ => none

private def observe (p : Program) (useLive : Bool) (result : Addr) :
    IO {v : Bool // resultOf result (runProgram (host useLive) [] 32 p) = some v} := do
  let world := host useLive
  let some [("result", cell)] := exports world p | throw (IO.userError "missing result export")
  unless cell == result do throw (IO.userError "changed the exported cell")
  let linked ← IO.ofExcept (checkLink p)
  let some (_, owner) := linked.linked.find? (fun (m, _) => m.body.any (·.1 == 0))
    | throw (IO.userError "missing provider")
  let some live := owner.vars.lookup "live" | throw (IO.userError "missing live cell")
  let some snapshot := owner.vars.lookup "snapshot" | throw (IO.userError "missing snapshot")
  match done : runProgram world [] 32 p with
  | .ok () t =>
    unless (show Option Nat from t.world.state) == some 0 && t.cellAt live == some ⟨some (.bool true), true⟩ &&
        t.cellAt snapshot == some ⟨some (.bool false), false⟩ do
      throw (IO.userError "expected the same callback write and stale snapshot")
    match found : readCell result t with
    | .ok (.bool value) _ => return ⟨value, by rw [done]; simp only [resultOf, found]⟩
    | _ => throw (IO.userError "missing Boolean result")
  | _ => throw (IO.userError "registration did not finish")

def main : IO Unit := do
  let kept := split "live"
  let changed := split "snapshot"
  let some [("result", result)] := exports World.probe source | throw (IO.userError "missing source export")
  let .ok (.ordered _) := checkMoveSchedule [] source kept
    | throw (IO.userError "refused the original binding")
  for useLive in [false, true] do
    let before ← observe source useLive result
    let moved ← observe kept useLive result
    let mutant ← observe changed useLive result
    unless before.val == useLive && moved.val == before.val do
      throw (IO.userError "the ordered move lost the live read")
    if different : before.val ≠ mutant.val then
      have _refuted : ¬ HoistedFunctionLink.OrderedLinks source changed := by
        intro links
        have same := congrArg (resultOf result) (links.equalRuns (host useLive) [] 32)
        exact different (Option.some.inj (before.property.symm.trans (same.trans mutant.property)))
      unless useLive do throw (IO.userError "the recorded false reply must agree")
    else if useLive then throw (IO.userError "the true reply must differ")
  let .error refusal := checkMoveSchedule [] source changed
    | throw (IO.userError "accepted the snapshot on the unrecorded branch")
  let expected := LinkedScheduleDifference.scopeBinding 3 4 "live"
  unless refusal.scheduleFailure.bind (·.scheduleDifference) == some expected do
    throw (IO.userError s!"expected a changed capture in the result initializer, got {refusal.reason}")
  if (checkMoveSchedule [] source changed true).isOk then
    throw (IO.userError "exchanges admitted the changed capture")

end
