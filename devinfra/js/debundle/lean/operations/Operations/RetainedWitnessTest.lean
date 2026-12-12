module

import Operations.RetainedWitness

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.RetainedCallback
open EsmSplit.Approaches.Operations EsmSplit.Approaches.Operations.RetainedWitness

/-- The provider owns a mutable binding and the callback that writes it.
Registration stays in the entry, which re-exports the live binding. -/
private def programs (raised : Bool) : Program × Program :=
  let finish := if raised then Stmt.throw (.str "after write") else .ret (.bool true)
  let defs : List (Nat × Stmt) := [(0, .varDecl "live"),
    (1, .funDecl (.mk (.fixed "callback") .normal false []
      [.expr (.assign (.var "live") (.bool true)), finish]))]
  let call : Nat × Stmt := (2, .decl .const "result" (.call (.host "register") [.var "callback"]))
  let names := [("live", "live"), ("result", "result")]
  let imports := [("live", "live"), ("callback", "callback")]
  (⟨"entry", [⟨"entry", [], defs ++ [call], names⟩]⟩,
   ⟨"entry", [⟨"provider", [], defs, imports⟩, ⟨"entry", [⟨"provider", imports⟩], [call], names⟩]⟩)

private def witness (source candidate : Program)
    (accepted : (checkMoveSchedule [] source candidate).isOk = true) : IO Addr := do
  let linked := (← IO.ofExcept (checkLink source)).forWorld host []
  if root : linked.ready.region = 0 then
    match units : executableUnits linked with
    | [(id, .decl .const "result" (.call (.host "register") [.var "callback"]), env)] =>
      match arg : linkedValue linked.ready env "callback", target : env.vars.lookup "result" with
      | some (.obj a), some _result =>
        have hit := reached linked root units arg target 20
        let s := { linked.ready with region := id + 1 }
        if route : hostFallback s "register" a then
          match allocated : s.objAt a, sent : toW (.obj a) s with
          | some o, .ok (.handle k) handed =>
            unless o.code matches some (.closure ..) do throw (IO.userError "expected a closure")
            match called : invoke 20 k (withHostState handed (some k)) with
            | .ok (.value (.prim p)) _next =>
              have _both := runs (n := 19) (p := p) (raised := false) accepted hit route allocated sent called
              pure a
            | .throw (.str reason) _next =>
              have _both := runs (n := 19) (p := .str reason) (raised := true) accepted hit route allocated sent called
              pure a
            | _ => throw (IO.userError "registration did not get a callback reply")
          | _, _ => throw (IO.userError "missing allocated callback or handoff")
        else throw (IO.userError "registration bypassed host fallback")
      | _, _ => throw (IO.userError "missing callback or result")
    | _ => throw (IO.userError "unexpected captured schedule")
  else throw (IO.userError "link did not finish at root")

def main : IO Unit := do
  for raised in [false, true] do
    let (source, candidate) := programs raised
    let callback ← if accepted : (checkMoveSchedule [] source candidate).isOk then
        witness source candidate accepted
      else throw (IO.userError "the ordered move failed")
    -- Binding the callback name to the live variable still links.
    let wrong := { candidate with modules := candidate.modules.map fun m =>
      if m.name != candidate.entry then m else
        { m with imports := [⟨"provider", [("live", "live"), ("live", "callback")]⟩] } }
    let .error refusal := checkMoveSchedule [] source wrong
      | throw (IO.userError "accepted a changed registration argument")
    unless refusal.scheduleFailure.bind (·.scheduleDifference) == some (.scopeBinding 0 2 "callback") do
      throw (IO.userError refusal.reason)
    for p in [source, candidate] do
      let some names := exports host p | throw (IO.userError "missing exports")
      let some live := names.lookup "live" | throw (IO.userError "missing live export")
      let some result := names.lookup "result" | throw (IO.userError "missing result export")
      let t ← match runProgram host [] 24 p with
        | .ok () t =>
          unless !raised && t.cellAt result == some ⟨some (.bool true), false⟩ do
            throw (IO.userError "wrong normal reply")
          pure t
        | .throw (.str "after write") t =>
          unless raised && t.cellAt result == some ⟨none, false⟩ do
            throw (IO.userError "throw initialized the result")
          pure t
        | _ => throw (IO.userError "unexpected registration outcome")
      let some k := t.world.state | throw (IO.userError "registration lost the slot")
      unless t.cellAt live == some ⟨some (.bool true), true⟩ && t.world.handed[k]? == some callback do
        throw (IO.userError "lost the shared write or saved handle")

end
