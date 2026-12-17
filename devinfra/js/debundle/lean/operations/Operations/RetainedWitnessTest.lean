module

import Operations.RetainedWitness

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.RetainedCallback
open EsmSplit.Approaches.Operations EsmSplit.Approaches.Operations.RetainedWitness

private inductive Exit where
  | normal
  | callbackThrow
  | suffixThrow
  deriving BEq

/-- The prefix initializes seed. The callback copies it into live before
returning or throwing. The suffix reads live through the provider import. -/
private def programs (exit : Exit) : Program × Program :=
  let finish := if exit == .callbackThrow then Stmt.throw (.str "after write") else .ret (.bool true)
  let defs : List (Nat × Stmt) := [(0, .decl .const "seed" (.str "prefix")), (1, .varDecl "live"),
    (2, .funDecl (.mk (.fixed "callback") .normal false []
      [.expr (.assign (.var "live") (.var "seed")), finish]))]
  let tail : List (Nat × Stmt) :=
    [(3, .decl .const "result" (.call (.host "register") [.var "callback"])),
     (4, .decl .const "seen" (.var "live"))] ++
    if exit == .suffixThrow then [(5, .throw (.var "seen"))] else []
  let names := [("seed", "seed"), ("live", "live"), ("result", "result"), ("seen", "seen")]
  let imports := [("seed", "seed"), ("live", "live"), ("callback", "callback")]
  (⟨"entry", [⟨"entry", [], defs ++ tail, names⟩]⟩,
   ⟨"entry", [⟨"provider", [], defs, imports⟩, ⟨"entry", [⟨"provider", imports⟩], tail, names⟩]⟩)

private def witness (source candidate : Program)
    (accepted : (checkMoveSchedule [] source candidate).isOk = true) : IO Addr := do
  let linked := (← IO.ofExcept (checkLink source)).forWorld host []
  if root : linked.ready.region = 0 then
    match units : executableUnits linked with
    | first :: (id, .decl .const "result" (.call (.host "register") [.var "callback"]), env) :: rest =>
      match prefixRun : runUnits 24 [first] linked.ready with
      | .ok () before =>
        match arg : linkedValue before env "callback", target : env.vars.lookup "result" with
        | some (.obj a), some result =>
          have hit := reached (n := 20) (pre := [first]) (rest := rest) linked root units prefixRun arg target
          let s := { before with region := id + 1 }
          if route : hostFallback s "register" a then
            match allocated : s.objAt a, sent : toW (.obj a) s with
            | some o, .ok (.handle k) handed =>
              unless o.code matches some (.closure ..) do throw (IO.userError "expected a closure")
              match called : startupRequest 20 (.call (.handle k) (.prim .undef) []) (withHostState handed (some k)) with
              | .ok (.value (.prim p)) next =>
                have resume := runs (n := 19) (p := p) (raised := false) accepted hit route allocated sent called
                match suffix : runUnits 24 rest { next.assign result p.val with region := 0 } with
                | .ok () t =>
                  have _both := resume.1 t suffix
                  pure a
                | .throw e t =>
                  have _both := resume.2 e t suffix
                  pure a
                | _ => throw (IO.userError "suffix did not finish")
              | .throw (.str reason) _next =>
                have _both := runs (n := 19) (p := .str reason) (raised := true) accepted hit route allocated sent called
                pure a
              | _ => throw (IO.userError "registration did not get a callback reply")
            | _, _ => throw (IO.userError "missing allocated callback or handoff")
          else throw (IO.userError "registration bypassed host fallback")
        | _, _ => throw (IO.userError "missing callback or result")
      | _ => throw (IO.userError "prefix did not complete")
    | _ => throw (IO.userError "unexpected captured schedule")
  else throw (IO.userError "link did not finish at root")

def main : IO Unit := do
  for exit in [Exit.normal, .callbackThrow, .suffixThrow] do
    let (source, candidate) := programs exit
    let callback ← if accepted : (checkMoveSchedule [] source candidate).isOk then
        witness source candidate accepted
      else throw (IO.userError "the ordered move failed")
    -- Binding the callback name to the live variable still links.
    let wrong := { candidate with modules := candidate.modules.map fun m =>
      if m.name != candidate.entry then m else
        { m with imports := [⟨"provider", [("seed", "seed"), ("live", "live"), ("live", "callback")]⟩] } }
    let .error refusal := checkMoveSchedule [] source wrong
      | throw (IO.userError "accepted a changed registration argument")
    unless refusal.scheduleFailure.bind (·.scheduleDifference) == some (.scopeBinding 1 3 "callback") do
      throw (IO.userError refusal.reason)
    for p in [source, candidate] do
      let some names := exports host p | throw (IO.userError "missing exports")
      let some seed := names.lookup "seed" | throw (IO.userError "missing prefix export")
      let some live := names.lookup "live" | throw (IO.userError "missing live export")
      let some result := names.lookup "result" | throw (IO.userError "missing result export")
      let some seen := names.lookup "seen" | throw (IO.userError "missing suffix export")
      let t ← match runProgram host [] 24 p with
        | .ok () t =>
          unless exit == .normal do throw (IO.userError "lost a throw")
          pure t
        | .throw (.str "after write") t =>
          unless exit == .callbackThrow do throw (IO.userError "unexpected callback throw")
          pure t
        | .throw (.str "prefix") t =>
          unless exit == .suffixThrow do throw (IO.userError "unexpected suffix throw")
          pure t
        | _ => throw (IO.userError "unexpected registration outcome")
      let written := some (Val.str "prefix")
      let resumed := exit != .callbackThrow
      unless t.cellAt seed == some ⟨written, false⟩ && t.cellAt live == some ⟨written, true⟩ &&
          t.cellAt result == some ⟨if resumed then some (.bool true) else none, false⟩ &&
          t.cellAt seen == some ⟨if resumed then written else none, false⟩ do
        throw (IO.userError "lost an earlier write or executed the suffix after a callback throw")
      let some k := t.world.state | throw (IO.userError "registration lost the slot")
      unless t.world.handed[k]? == some callback do
        throw (IO.userError "lost the saved handle")

end
