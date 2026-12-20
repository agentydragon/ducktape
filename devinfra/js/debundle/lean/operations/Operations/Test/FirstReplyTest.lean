module

import Operations.Reply.SelfRead
import Operations.Reply.Successor

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.InteractiveCall

private def plan : Two.Plan :=
  ⟨⟨"register", [.ok (.bool true), .ok (.bool false), .error (.str "offline")]⟩,
   ⟨"report", [.ok (.num 0)]⟩⟩

/-- Reenter before replying. Both report arguments yield the same receipt. -/
private abbrev host (reply : Answer) (queued := false) : World where
  σ := Unit
  init := ()
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, s => (.call (.handle k) (.prim .undef) [], s)
    | .value (.prim (.num 7)), s =>
      match reply with
      | .ok v => (.done (.prim v), s)
      | .error e => (.throw (.prim e), s)
    | .host "report" (.prim .undef) [.prim (.bool _)] false, s => (.done (.prim (.num 0)), s)
    | .host "queueMicrotask" (.prim .undef) [.handle k] false, s =>
      if queued then (.enqueueMicrotask (.handle k), s) else (.unknown "unexpected enqueue", s)
    | .value (.prim .undef), s =>
      if queued then (.done (.prim .undef), s) else (.unknown "unexpected acknowledgement", s)
    | _, s => (.unknown "unexpected interaction", s)

private def program (binding : String) (computed : Bool) (operand := "selected") (queued := false) : Program :=
  let reset := Expr.func (.mk (.fixed "") .arrow false [] [.expr (.assign (.var "live") (.bool false))])
  let later := if queued then [Stmt.expr (.call (.host "queueMicrotask") [reset])] else []
  let provider : List (Nat × Stmt) :=
    [(0, .decl .let_ "live" (.bool false)), (1, .decl .const "snapshot" (.var "live")),
     (2, .funDecl (.mk (.fixed "write") .normal false []
       (.expr (.assign (.var "live") (.bool true)) :: later ++ [.ret (.num 7)])))]
  -- Spend different amounts of fuel reaching each dispatch.
  let callee (name : String) : Expr :=
    if computed then .cond (.bool true) (.host name) (.host "unused") else .host name
  let entry : List (Nat × Stmt) :=
    [(3, .decl .const "reply" (.call (callee "register") [.var "write"])),
     (4, .decl .const "receipt" (.call (callee "report") [.cond (.var "reply") (.var operand) (.bool false)]))]
  ⟨"entry", [
    ⟨"provider", [], provider, [("write", "write"), ("live", "live"), ("snapshot", "snapshot")]⟩,
    ⟨"entry", [⟨"provider", [("write", "write"), (binding, "selected")]⟩], entry, [("receipt", "receipt")]⟩]⟩

private def exercise (n : Nat) (stale : Bool) (r : Answer) (queued := false) : IO Unit := do
  let p := program "live" false (queued := queued)
  let q := program (if stale then "snapshot" else "live") true (queued := queued)
  let w := host r queued
  let links ← IO.ofExcept (checkProbePair p q)
  -- The primitive protocol alone sees two false cells, even on a truthy reply.
  let cert ← IO.ofExcept (Two.checkLinked links w [] n (2, 0) (2, 0) plan)
  let a := cert.source.cut.reached
  let b := cert.target.cut.reached
  unless b.request.spare < a.request.spare do throw (IO.userError "computed register did not spend more fuel")
  let some live := a.request.env.vars.lookup "selected" | throw (IO.userError "missing live import")
  let some receipt := a.request.env.vars.lookup "receipt" | throw (IO.userError "missing receipt")
  unless a.request.state.cellAt live == some ⟨some (.bool false), true⟩ do
    throw (IO.userError "live was already changed before registration")

  let reported : Two.Reply plan.second := ⟨.ok (.num 0), by simp [plan]⟩
  let second := match r with
    | .ok _ => some reported
    | .error _ => none
  unless cert.source.checkReplies r second matches .error "reply changed state" do
    throw (IO.userError "source realized a state-changing primitive reply")
  unless cert.target.checkReplies r second matches .error "reply changed state" do
    throw (IO.userError "target realized a state-changing primitive reply")

  -- Match the actual successor at both budgets. Rolling back only the live
  -- cell must fail even with the same reply, callback handle and host state.
  let actual := a.request.dispatch a.request.state
  let written ← match actual with
    | .ok _ t | .throw _ t => pure t
    | _ => throw (IO.userError "callback did not finish")
  let [.obj fn] := a.request.args | throw (IO.userError "missing callback")
  unless written.world.handed[0]? == some fn && written.cellAt live == some ⟨some (.bool true), true⟩ do
    throw (IO.userError "lost the callback handle or its write")
  let ⟨_⟩ ← IO.ofExcept (checkReply actual (answer r written))
  let .ok () rolledBack := setCell live (.bool false) written | throw (IO.userError "missing live cell")
  unless checkReply actual (answer r rolledBack) matches .error "reply changed state" do
    throw (IO.userError "same scalar hid the lost write")

  if queued then
    let [.microtask (.obj job)] := written.jobs.toList | throw (IO.userError "expected one queued reset")
    unless written.world.handed[1]? == some job && job != fn do
      throw (IO.userError "wrong queued callback")
    unless checkReply actual (answer r {written with jobs := #[]}) matches .error "reply changed state" do
      throw (IO.userError "dropping only the pending job passed the reply check")

  let left := a.segment.next a.request.dispatch 0
  let right := b.segment.next b.request.dispatch 0
  let result := Machine.runProgram w [] (n+2) p
  let ⟨_⟩ ← IO.ofExcept (checkEnd result (Machine.runProgram w [] (n+2) q))
  match r with
  | .error e =>
    unless (left matches .error "prior call did not return") &&
        (right matches .error "prior call did not return") && written.cellAt receipt == some ⟨none, false⟩ do
      throw (IO.userError "report ran after a first throw")
    let small := if a.request.spare ≤ b.request.spare then actual else b.request.dispatch b.request.state
    let ⟨failed⟩ ← IO.ofExcept (checkReply small (.throw e.val written))
    have _both := Two.raisedFirst cert.source.cut cert.target.cut cert.initial (e := e) failed
    let ⟨_⟩ ← IO.ofExcept (checkEnd result (.throw e.val written))
    pure ()
  | .ok v =>
    let .ok () done := result | throw (IO.userError "report did not complete")
    let .ok () sync := beforeJobs w [] (n+2) p | throw (IO.userError "missing synchronous return")
    unless sync.jobs == written.jobs && sync.cellAt live == written.cellAt live &&
        sync.cellAt receipt == some ⟨some (.num 0), false⟩ && done.cellAt receipt == sync.cellAt receipt &&
        done.jobs.isEmpty && done.cellAt live == some ⟨some (.bool (!queued)), true⟩ do
      throw (IO.userError "wrong checkpoint order for the report and live write")
    let x ← IO.ofExcept left
    let y ← IO.ofExcept right
    -- Even the stale import agrees through the first dispatch.
    have _successor := Two.sameReturn cert.source.cut cert.target.cut cert.initial x y
    let l : Two.Pending w n := ⟨_, _, x.later⟩
    let k : Two.Pending w n := ⟨_, _, y.later⟩
    let .bool chosen := v | throw (IO.userError "expected Boolean reply")
    unless k.call.spare < l.call.spare && l.request.callee == .host "report" &&
        k.request.callee == .host "report" && l.request.args == [.bool chosen] &&
        k.request.args == [.bool (chosen && !stale)] do
      throw (IO.userError "second request missed the callback write or selected the wrong import")
    let replay ← IO.ofExcept (a.segment.next (fun _ => answer r rolledBack) 0)
    unless replay.later.request.args == [.bool false] do
      throw (IO.userError "report ignored the rollback of the live cell")
    if queued then
      -- Drain the actual returned store too early. Both runs end in the
      -- same state, even though the report or its pending queue differs.
      let .ok () early := Machine.drainJobs (n+2) (n+2) written | throw (IO.userError "early drain stopped")
      let wrong ← IO.ofExcept (a.segment.next (fun _ => answer r early) 0)
      unless l.call.state.jobs == written.jobs && wrong.later.request.state.jobs.isEmpty &&
          wrong.later.request.args == [.bool false] do
        throw (IO.userError "expected the early reset to precede report")
      let refused := Two.checkRelated plan.second (Two.afterReturn x) (.waiting ⟨_, _, wrong.later⟩)
      let reason := if chosen then "request changed" else "state at request changed"
      let .error msg := refused | throw (IO.userError "premature drain passed the continuation check")
      unless msg == reason do throw (IO.userError msg)
      let earlyEnd := MachineSites.checkpoint (n+2) (wrong.later.resume wrong.later.request.dispatch)
      let ⟨_⟩ ← IO.ofExcept (checkEnd result earlyEnd)
    let compared := Two.checkRelated plan.second (Two.afterReturn x) (Two.afterReturn y)
    if chosen && stale then
      unless compared matches .error "request changed" do
        throw (IO.userError "equal final states hid a changed report argument")
    else
      let ⟨rel⟩ ← IO.ofExcept compared
      let small := if l.call.spare ≤ k.call.spare then Two.afterReturn x else Two.afterReturn y
      let ⟨served⟩ ← IO.ofExcept (Two.checkHandles (some reported) small)
      have _ends := Two.resumeReturned cert.source.cut cert.target.cut cert.initial x y rel reported served
      pure ()

/-- Instantiate the proof from the reached cut, without asking the machine
to evaluate the second operand or to find a successful second request. -/
private def proveBranch {w : World} {p : Program} {n : Nat}
    (first : MachineCallBoundary.Cut p w [] (n+17)) (chosen : Bool)
    (reply receipt : Addr) (realm : w.errorRealm = none) : IO Unit := do
  match shape : first.segment.rest, ok : first.request.dispatch first.request.state with
  | (id, .decl .const dest (.call (.cond (.bool true) (.host op) unused)
      [.cond (.var test) (.var operand) (.bool false)]), env) :: rest, .ok (.bool flag) t =>
    let .isTrue eq := (inferInstance : Decidable (operand = dest))
      | throw (IO.userError "expected a self-reference")
    let .isTrue h := (inferInstance : Decidable
      (first.request.env.vars.lookup first.request.dest = some reply ∧
       t.cellAt reply = some ⟨none, false⟩ ∧ env.vars.lookup test = some reply))
      | throw (IO.userError "test did not read the first reply binding")
    unless flag == chosen do throw (IO.userError "wrong first reply")
    let site : MachineCallBoundary.SelfRead.Site first flag :=
      ⟨t, ok, reply, h.1, h.2.1, id, env, op, test, dest, unused, rest, by rw [shape, eq]; rfl, h.2.2⟩
    match flag, site with
    | false, a =>
      have _masked := a.masked
      pure ()
    | true, a =>
      let .isTrue pending := (inferInstance : Decidable
        (a.env.vars.lookup a.dest = some receipt ∧ receipt ≠ a.reply ∧ a.returned.cellAt receipt = some ⟨none, false⟩))
        | throw (IO.userError "missing uninitialized receipt")
      have _selected := a.selected realm pending.1 pending.2.1 pending.2.2
      pure ()
  | _, _ => throw (IO.userError "expected the conditional initializer after registration")

/-- The receipt is still in its temporal dead zone while evaluating
`const receipt = report(reply ? receipt : false)`. -/
private def selfRead (n : Nat) (chosen : Bool) : IO Unit := do
  let p := program "live" true "receipt"
  let w := host (.ok (.bool chosen))
  let link := (← IO.ofExcept (checkLink p)).forWorld w []
  let first ← IO.ofExcept (MachineCallBoundary.findCall link (n+17) 2)
  let vars := first.request.env.vars
  let some live := vars.lookup "selected" | throw (IO.userError "missing live import")
  let some reply := vars.lookup "reply" | throw (IO.userError "missing reply")
  let some receipt := vars.lookup "receipt" | throw (IO.userError "missing receipt")
  proveBranch first chosen reply receipt rfl
  let next := first.segment.next first.request.dispatch 0
  let result := Machine.runProgram w [] (n+19) p
  if chosen then
    let .throw (.error .reference "cannot access 'receipt' before initialization") t := result
      | throw (IO.userError "expected the selected self-read to throw")
    if next.isOk || t.cellAt receipt != some ⟨none, false⟩ ||
        t.cellAt live != some ⟨some (.bool true), true⟩ || t.cellAt reply != some ⟨some (.bool true), false⟩ then
      throw (IO.userError "TDZ ran report or lost the preceding writes")
    unless checkEnd result result matches .error "opaque diagnostic" do
      throw (IO.userError "matching TDZ diagnostics certified completion")
  else
    let step ← IO.ofExcept next
    let call := step.later.request
    unless call.callee == .host "report" && call.args == [.bool false] &&
        call.state.cellAt receipt == some ⟨none, false⟩ do
      throw (IO.userError "the unselected self-read blocked report(false)")
    let .ok () t := result | throw (IO.userError "masked self-read stopped")
    unless t.cellAt receipt == some ⟨some (.num 0), false⟩ && t.cellAt live == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "masked self-read lost the receipt or callback write")

public def main : IO Unit := do
  for n in [62, 98] do
    for chosen in [false, true] do selfRead (n-17) chosen
    for r in plan.first.answers do exercise n false r (queued := true)
    for stale in [false, true] do
      for r in plan.first.answers do
        exercise n stale r
