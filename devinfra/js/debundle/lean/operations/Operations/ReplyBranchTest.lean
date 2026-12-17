module

import Operations.MissedReply
import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.StateMatch

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.MissedReply

/-- Both replies follow the same reentrant write. Only the reply controls
whether the suffix reads the imported binding. -/
private def host (reply : Primitive) : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle k] false, none => (.call (.handle k) (.prim .undef) [], some k)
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
private def split (binding : String) : Program :=
  ⟨"entry", [
    ⟨"provider", [], provider, [("write", "write"), ("live", "live"), ("snapshot", "snapshot")]⟩,
    ⟨"entry", [⟨"provider", [("write", "write"), (binding, "live")]⟩], entry, [("result", "result")]⟩]⟩

private def observe (p : Program) (reply : Primitive) (useLive : Bool) (result : Addr) :
    IO {v : Bool // Reached (host reply) [] 29 p result useLive (.bool v)} := do
  let world := host reply
  let some [("result", cell)] := exports world p | throw (IO.userError "missing result export")
  unless cell == result do throw (IO.userError "changed the exported cell")
  let linked := (← IO.ofExcept (checkLink p)).forWorld world []
  let some (_, owner) := linked.linked.find? (fun (m, _) => m.body.any (·.1 == 0))
    | throw (IO.userError "missing provider")
  let some live := owner.vars.lookup "live" | throw (IO.userError "missing live cell")
  let some snapshot := owner.vars.lookup "snapshot" | throw (IO.userError "missing snapshot")
  match units : unitsOf linked.linked with
  | [a, b, c, d, (id, .decl .const x (.cond (.var test) (.var binding) (.bool false)), env)] =>
    match Machine.runUnits 32 [a, b, c, d] linked.ready, ran : runUnits 32 [a, b, c, d] linked.ready with
    | .ok () s, .ok () legacy =>
      -- The ordered-link refusal still uses the evaluator. Its proof must
      -- describe the very same state reached after machine reentry.
      let some ⟨same⟩ := StateMatch.state (w := host reply) legacy s
        | throw (IO.userError "the refusal proof and machine disagree after registration")
      unless (show Option Nat from s.world.state) == some 0 && s.cellAt live == some ⟨some (.bool true), true⟩ &&
          s.cellAt snapshot == some ⟨some (.bool false), false⟩ do
        throw (IO.userError "expected the same callback write and stale snapshot")
      match answer : linkedValue s env test, read : linkedValue s env binding with
      | some raw, some (.bool value) =>
        match truth : toBoolean raw world.hostObject with
        | .ok branch =>
          if h : branch = useLive ∧ env.vars.lookup x = some result ∧ s.cellAt result = some ⟨none, false⟩ then
            let expected := if useLive then value else false
            let .ok () final := Machine.runProgram world [] 32 p
              | throw (IO.userError "the machine did not complete the conditional read")
            unless final.cellAt result == some ⟨some (.bool expected), false⟩ &&
                final.cellAt live == s.cellAt live && final.cellAt snapshot == s.cellAt snapshot do
              throw (IO.userError "unexpected result or changed provider cell after the conditional read")
            return ⟨value, .intro (pre := [a, b, c, d]) (id := id) (env := env) (reply := test)
              (binding := binding) (target := x) linked units (ran.trans (congrArg (Res.ok ()) same))
              answer (by rw [truth, h.1]) read h.2.1 h.2.2⟩
          else throw (IO.userError "wrong reply or target binding")
        | _ => throw (IO.userError "unmodeled reply")
      | _, _ => throw (IO.userError "missing conditional operand")
    | _, _ => throw (IO.userError "registration did not finish")
  | _ => throw (IO.userError "unexpected schedule")

def main : IO Unit := do
  let kept := split "live"
  let changed := split "snapshot"
  let some [("result", result)] := exports World.probe source | throw (IO.userError "missing source export")
  let .ok (.ordered _) := checkMoveSchedule [] source kept
    | throw (IO.userError "refused the original binding")
  for (reply, useLive) in [(Primitive.bool false, false), (.bool true, true), (.str "", false), (.str "read", true)] do
    let before ← observe source reply useLive result
    let moved ← observe kept reply useLive result
    let mutant ← observe changed reply useLive result
    unless before.val && moved.val do throw (IO.userError "the ordered move lost the live read")
    if different : before.val ≠ mutant.val then
      have distinct : Val.bool before.val ≠ .bool mutant.val := fun eq => different (Val.bool.inj eq)
      have _masked := same_iff_masked before.property mutant.property distinct
      if chosen : useLive = true then
        have _refuted : ¬ OrderedLinks source changed ∧ (checkMoveSchedule [] source changed).isOk = false := by
          subst useLive
          exact refuses before.property mutant.property distinct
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
