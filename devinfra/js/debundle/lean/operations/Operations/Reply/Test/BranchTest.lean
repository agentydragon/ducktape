module

import Operations.Machine.MissedReplyCheck
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Equivalence.StateMatch

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.MachineMissedReply

/-- Both replies follow the same reentrant write. Only the reply controls
whether the suffix reads the imported binding. -/
private def host (reply : Primitive) : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle k] false, none => (.call (.handle k) (.prim .undef) [], some k)
    | .host "queueMicrotask" (.prim .undef) [job] false, st => (.enqueueMicrotask job, st)
    | .value (.prim .undef), st => (.done (.prim .undef), st)
    | .value (.prim (.num 7)), some k => (.done (.prim reply), some k)
    | _, st => (.unknown "unexpected registration step", st)

private instance (reply : Primitive) : DecidableEq (host reply).σ := by
  change DecidableEq (Option Nat)
  infer_instance

private def provider : List (Nat × Stmt) :=
  [(0, .decl .let_ "live" (.bool false)), (1, .decl .const "snapshot" (.var "live")),
   (2, .funDecl (.mk (.fixed "write") .normal false []
     [.expr (.assign (.var "live") (.bool true)), .ret (.num 7)]))]

private def entry : List (Nat × Stmt) :=
  [(3, .decl .const "reply" (.call (.host "register") [.var "write"])),
   (4, lastRead "reply" "live" "result")]

private def source : Program :=
  ⟨"entry", [⟨"entry", [], provider ++ entry, [("result", "result")]⟩]⟩

/-- The mutation changes just one import. The provider's write still
targets its own live cell, and both versions export the same result cell. -/
private def split (binding : String) (body := entry) (extra : List (Name × Name) := []) : Program :=
  ⟨"entry", [
    ⟨"provider", [], provider, [("write", "write"), ("live", "live"), ("snapshot", "snapshot")]⟩,
    ⟨"entry", [⟨"provider", ([("write", "write"), (binding, "live")] ++ extra)⟩], body, [("result", "result")]⟩]⟩

private def reach (count : Nat) (p : Program) (reply : Primitive) (useLive : Bool) (result : Addr) :
    IO (Σ v : Bool, Reached (host reply) [] 24 p result useLive (.bool v)) := do
  let world := host reply
  let some [("result", cell)] := exports world p | throw (IO.userError "missing result export")
  unless cell == result do throw (IO.userError "changed the exported cell")
  let linked := (← IO.ofExcept (checkLink p)).forWorld world []
  let some (_, owner) := linked.linked.find? (fun (m, _) => m.body.any (·.1 == 0))
    | throw (IO.userError "missing provider")
  let some live := owner.vars.lookup "live" | throw (IO.userError "missing live cell")
  let some snapshot := owner.vars.lookup "snapshot" | throw (IO.userError "missing snapshot")
  let us := unitsOf linked.linked
  let pre := us.take count
  match tail : us.drop count with
  | [(id, .decl .const x (.cond (.var test) (.var binding) (.bool false)), env)] =>
    have units := (List.take_append_drop count us).symm.trans (congrArg (pre ++ ·) tail)
    match ran : Machine.runUnits 32 pre linked.ready with
    | .ok () s =>
      unless (show Option Nat from s.world.state) == some 0 && s.cellAt live == some ⟨some (.bool true), true⟩ &&
          s.cellAt snapshot == some ⟨some (.bool false), false⟩ do
        throw (IO.userError "expected the same callback write and stale snapshot")
      match answer : readVar env test s, read : readVar env binding s with
      | .ok raw t, .ok (.bool value) u =>
        let some ⟨left⟩ := StateMatch.state (w := host reply) t s
          | throw (IO.userError "effectful reply read")
        let some ⟨right⟩ := StateMatch.state (w := host reply) u s
          | throw (IO.userError "effectful binding read")
        match truth : toBoolean raw world.hostObject with
        | .error _ => throw (IO.userError "unmodeled reply")
        | .ok branch =>
          let .isTrue h := (inferInstance : Decidable
            (branch = useLive ∧ env.vars.lookup x = some result ∧ s.cellAt result = some ⟨none, false⟩))
            | throw (IO.userError "wrong target binding")
          have answered : readVar env test s = .ok raw s := by rw [answer, left]
          have picked : toBoolean raw world.hostObject = .ok useLive := by rw [truth, h.1]
          have operand : readVar env binding s = .ok (.bool value) s := by rw [read, right]
          let final := {s.assign result (if useLive then .bool value else .bool false) with region := 0}
          unless final.cellAt live == s.cellAt live && final.cellAt snapshot == s.cellAt snapshot do
            throw (IO.userError "changed provider cell after the conditional read")
          return ⟨value, ⟨linked, pre, id, env, test, binding, x, s, raw, units,
            ran, answered, picked, operand, h.2.1, h.2.2⟩⟩
      | _, _ => throw (IO.userError "missing conditional operand")
    | _ => throw (IO.userError "registration did not finish")
  | _ => throw (IO.userError "unexpected schedule")

private def observe (p : Program) (reply : Primitive) (useLive : Bool) (result : Addr) :
    IO (Σ v : Bool, Observation (host reply) [] 24 p result useLive (.bool v)) := do
  let ⟨v, hit⟩ ← reach 4 p reply useLive result
  let .isTrue drained := (inferInstance : Decidable (hit.atRead.jobs = #[] ∧ hit.atRead.microtaskErrors = #[]))
    | throw (IO.userError "callback left jobs or checkpoint errors")
  return ⟨v, hit.clean drained.1 drained.2⟩

/-- The final declaration runs before the queued function throws. A checkpoint stop
keeps the write for inspection but does not count as a successful observation. -/
private def failedCheckpoint (reply : Bool) : IO Unit := do
  let task := Expr.func (.mk (.fixed "") .normal false [] [.throw (.str "queued")])
  let body := entry.take 1 ++ [(5, Stmt.expr (.call (.host "queueMicrotask") [task]))] ++ entry.drop 1
  let p := split "live" body
  let some [("result", result)] := exports World.probe p | throw (IO.userError "missing dirty result export")
  let ⟨v, hit⟩ ← reach 5 p (.bool reply) reply result
  unless v && hit.atRead.microtaskErrors.isEmpty do throw (IO.userError "unexpected state before conditional write")
  have _module := hit.before
  have _cell := hit.cell
  match step : Machine.stepJob 32 hit.written with
  | .ok (some (.microtask _, reaction)) stopped =>
    let .isTrue conditions := (inferInstance : Decidable
      (stopped.jobs = #[] ∧ stopped.microtaskErrors ≠ #[]))
      | throw (IO.userError "expected a drained queue with a reported error")
    let .error (.str "queued") := reaction.completion | throw (IO.userError "task did not throw queued")
    unless stopped.microtaskErrors == #[.str "queued"] &&
        stopped.cellAt result == some ⟨some (.bool reply), false⟩ do
      throw (IO.userError "throwing microtask lost the conditional write or the error")
    have failed := hit.reported step conditions.1 conditions.2
    have _noResult : observed result (Machine.runProgram (host (.bool reply)) [] 32 p) = none := by rw [failed]; rfl
    pure ()
  | _ => throw (IO.userError "expected one throwing microtask at the checkpoint")

/-- Both layouts read the same live cell on a truthy reply. A suspension inside
that branch could retain the additional import, so structural agreement alone
cannot transfer the machine execution. -/
private def unsupportedScope : IO Unit := do
  let pause := Expr.binary .add (.prim .awaitValue [.var "live"]) (.num 1)
  let body := entry.take 1 ++ [(4, Stmt.decl .const "result" (.cond (.var "reply") pause (.bool false)))]
  let pair ← IO.ofExcept (checkProbePair (split "live" body) (split "live" body [("snapshot", "unused")]))
  let structural ← IO.ofExcept (checkLinkedMove [] pair)
  if OrderedMachine.compatible (OrderedMachine.active pair.before) (OrderedMachine.active pair.after) then
    throw (IO.userError "accepted the changed scope at a suspension")
  if (structural.placement.before? pair 32).isSome then
    throw (IO.userError "transferred the missed-reply comparison through an unsupported scope")

def main : IO Unit := do
  unsupportedScope
  failedCheckpoint true
  failedCheckpoint false
  let kept := split "live"
  let changed := split "snapshot"
  let some [("result", result)] := exports World.probe source | throw (IO.userError "missing source export")
  let .ok (.ordered _) := checkMoveSchedule [] source kept
    | throw (IO.userError "refused the original binding")
  for (reply, useLive) in [(Primitive.bool false, false), (.bool true, true), (.str "", false), (.str "read", true)] do
    let before ← observe source reply useLive result
    let moved ← observe kept reply useLive result
    let mutant ← observe changed reply useLive result
    unless before.1 && moved.1 do throw (IO.userError "the ordered move lost the live read")
    if different : before.1 ≠ mutant.1 then
      have distinct : Val.bool before.1 ≠ .bool mutant.1 := fun eq => different (Val.bool.inj eq)
      have _masked := same_iff_masked before.2 mutant.2 distinct
      if chosen : useLive = true then
        have _noFamily : ¬ MachineFamily.CheckedFor (· = host reply) source changed := by
          subst useLive
          exact not_family rfl before.2 mutant.2 distinct
        let .isTrue ok := (inferInstance : Decidable
          (OrderedMachine.compatible (OrderedMachine.active before.2.link)
            (OrderedMachine.active mutant.2.link) = true))
          | throw (IO.userError "unsupported machine comparison")
        have _refuted : ¬ OrderedLinks source changed ∧ (checkMoveSchedule [] source changed).isOk = false := by
          subst useLive
          exact refuses before.2 mutant.2 distinct ok
        pure ()
    else throw (IO.userError "the mutant must read the stale cell")
  let .error refusal := checkMoveSchedule [] source changed
    | throw (IO.userError "accepted the snapshot on the unrecorded branch")
  let expected := LinkedScheduleDifference.scopeBinding 3 4 "live"
  unless refusal.scheduleFailure.bind (·.scheduleDifference) == some expected do
    throw (IO.userError s!"expected a changed capture in the result initializer, got {refusal.reason}")
  if (checkMoveSchedule [] source changed true).isOk then
    throw (IO.userError "exchanges admitted the changed capture")

end
