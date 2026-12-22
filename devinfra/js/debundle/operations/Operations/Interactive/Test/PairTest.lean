module

import Operations.Interactive.Pair

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations.InteractiveCall

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

private def yes : Answer := .ok (.bool true)
private def no : Answer := .ok (.bool false)
private def failed : Answer := .error (.str "offline")

private def plan : Two.Plan :=
  ⟨⟨"choose", [yes, failed, no]⟩, ⟨"report", [yes, failed, no]⟩⟩

private def exampleProgram (denied : Expr) (endValue : Expr := .num 4)
    (choose : Expr := .host "choose") : Program :=
  Program.single [
    .decl .const "grant" (.call choose []),
    .decl .const "receipt" (.call (.host "report") [.cond (.var "grant") (.num 1) denied]),
    .decl .const "result" (.cond (.var "receipt") (.num 3) endValue)]

private def source := exampleProgram (.num 2)

private def compareWith (p : Program) (spec : Two.Plan := plan) :=
  (checkProbePair source p).bind fun links =>
    Two.checkLinked links World.probe [] 98 (0, 0) (0, 0) spec

private def changedStore : IO Unit := do
  let stamped (denied : Expr) := Program.single [
    .decl .const "grant" (.call (.host "choose") []),
    .decl .const "stamp" (.cond (.var "grant") (.num 0) denied),
    .decl .const "receipt" (.call (.host "report") [.num 2])]
  let links ← IO.ofExcept (checkProbePair (stamped (.num 1)) (stamped (.num 3)))
  let check := Two.checkLinked links World.probe [] 98 (0, 1) (0, 1)
  let _ ← IO.ofExcept (check {plan with first := {plan.first with answers := [yes]}})
  unless check plan matches .error "state at request changed" do
    throw (IO.userError "identical report arguments hid different bindings at the second request")

private inductive Mode where
  | deny
  | firstThrow
  | secondThrow
  | changedState
  deriving BEq

private abbrev host (mode : Mode) : World where
  σ := Bool
  init := false
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun
    | .host "choose" (.prim .undef) [] false, s =>
      if mode == .firstThrow then (.throw (.prim (.str "offline")), s)
      else (.done (.prim (.bool false)), s)
    | .host "report" (.prim .undef) [.prim (.num n)] false, s =>
      if n != 2 then (.unknown "wrong report", s)
      else if mode == .secondThrow then (.throw (.prim (.str "offline")), s)
      else (.done (.prim (.bool true)), mode == .changedState)
    | _, s => (.unknown "unexpected call", s)

private def concrete (mode : Mode) : IO Unit := do
  let candidate := exampleProgram (.binary .add (.num 1) (.num 1)) (.num 4)
    (.cond (.bool true) (.host "choose") (.host "unused"))
  let links ← IO.ofExcept (checkProbePair source candidate)
  let cert ← IO.ofExcept (Two.checkLinked links (host mode) [] 98 (0, 0) (0, 0) plan)
  unless cert.target.cut.call.spare < cert.source.cut.call.spare do
    throw (IO.userError "computed callee did not change the first dispatch budget")
  let deny : Two.Reply plan.first := ⟨no, by simp [plan]⟩
  let approve : Two.Reply plan.second := ⟨yes, by simp [plan]⟩
  if mode == .firstThrow then
    let stop : Two.Reply plan.first := ⟨failed, by simp [plan]⟩
    let ⟨_⟩ ← IO.ofExcept (cert.checkRealization stop none)
    unless cert.checkRealization stop (some approve) matches .error "extra reply after first throw" do
      throw (IO.userError "accepted a reply to a skipped request")
    return
  let .waiting l ← IO.ofExcept (cert.source.advance no) | throw (IO.userError "missing report")
  let .waiting r ← IO.ofExcept (cert.target.advance no) | throw (IO.userError "missing target report")
  unless r.call.spare < l.call.spare do
    throw (IO.userError "computed argument did not change the second dispatch budget")
  unless cert.checkRealization deny none matches .error "missing second reply" do
    throw (IO.userError "realized a return without a report reply")
  match mode with
  | .changedState =>
    unless cert.checkRealization deny (some approve) matches .error "reply changed state" do
      throw (IO.userError "ignored state mutation during the second reply")
  | .secondThrow =>
    let ⟨_⟩ ← IO.ofExcept (cert.checkRealization deny (some ⟨failed, by simp [plan]⟩))
    let .throw (.str "offline") _ := Machine.runProgram (host mode) [] 100 source
      | throw (IO.userError "expected the report to throw")
    pure ()
  | _ =>
    let ⟨_⟩ ← IO.ofExcept (cert.checkRealization deny (some approve))
    unless cert.checkRealization deny (some ⟨no, by simp [plan]⟩) matches .error "reply value changed" do
      throw (IO.userError "accepted a permitted but unrealized second answer")

public def main : IO Unit := do
  for mode in [Mode.deny, .firstThrow, .secondThrow, .changedState] do
    concrete mode
  changedStore
  let candidate := exampleProgram (.binary .add (.num 1) (.num 1))
  let accepted ← IO.ofExcept (compareWith candidate)
  have _forward := accepted.equivalent
  have _backward := accepted.equivalent.symm
  for (r, expected) in [(yes, Val.num 1), (no, .num 2)] do
    let .waiting s ← IO.ofExcept (accepted.source.advance r)
      | throw (IO.userError "a return did not reach the second request")
    unless s.request.callee == .host "report" && s.request.args == [expected] do
      throw (IO.userError "second request ignored the first reply")
    let .throw (.str "offline") _ := s.finish failed
      | throw (IO.userError "second throw did not skip the suffix")
  let .done (.throw (.str "offline") _) ← IO.ofExcept (accepted.source.advance failed)
    | throw (IO.userError "first throw reached the second request")

  let wrongArg := exampleProgram (.num 5)
  let _ ← IO.ofExcept (compareWith wrongArg {plan with first := {plan.first with answers := [yes]}})
  unless compareWith wrongArg matches .error "request changed" do
    throw (IO.userError "missed a denial-only request change")
  let wrongSuffix := exampleProgram (.num 2) (.num 6)
  let _ ← IO.ofExcept (compareWith wrongSuffix {plan with second := {plan.second with answers := [yes]}})
  unless compareWith wrongSuffix matches .error "normal state changed" do
    throw (IO.userError "missed a second denial changing the final value")
  unless compareWith candidate {plan with second := {plan.second with answers := []}} matches
      .error "empty protocol" do
    throw (IO.userError "accepted an unanswered second request")
  let links ← IO.ofExcept (checkProbePair source source)
  if (Two.checkLinked links World.probe [] 98 (0, 1) (0, 1) plan).isOk then
    throw (IO.userError "matching missing requests counted as equivalence")
