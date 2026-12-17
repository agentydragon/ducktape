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
    (checked : Checked [] source candidate false) : IO Addr := do
  let some ⟨ev⟩ := checked.placement.machine | throw (IO.userError "missing machine evidence")
  let pair ← IO.ofExcept (checkProbePair source candidate)
  let l := pair.before.forWorld host []
  let r := pair.after.forWorld host []
  let .isTrue root := (inferInstance : Decidable (l.ready.region = 0))
    | throw (IO.userError "link did not finish at root")
  let found ← IO.ofExcept (MachineSites.locate 17 1 (OrderedMachine.active l) l.ready .host)
  unless found.dest == "result" && found.arg == "callback" && found.cut.operation == "register" do
    throw (IO.userError "unexpected captured schedule")
  have hit := MachineSites.Reached.active l root found
  let c := found.cut
  let .isTrue callee := (inferInstance : Decidable (c.callee = .host "register"))
    | throw (IO.userError "unexpected registration callee")
  match arg : c.argument with
  | .obj a =>
    let some o := c.atCall.objAt a | throw (IO.userError "missing allocated callback")
    unless o.code matches some (.closure ..) do throw (IO.userError "expected a closure")
    let .isTrue route := (inferInstance : Decidable (hostFallback c.atCall "register" a = true))
      | throw (IO.userError "registration bypassed host fallback")
    match sent : toW (.obj a) c.atCall with
    | .ok (.handle k) handed =>
      match called : machineRequest 20 (.call (.handle k) (.prim .undef) []) (withHostState handed (some k)) with
      | .ok (.value (.prim p)) next =>
        have _both := machineRuns (p := p) (raised := false) ev l r hit callee arg route sent called
        match MachineSites.checkpoint 32 (Machine.runUnits 32 c.rest (c.after p.val next)) with
        | .ok () _ | .throw _ _ => pure a
        | _ => throw (IO.userError "suffix did not finish")
      | .throw (.str reason) _ =>
        have _both := machineRuns (p := .str reason) (raised := true) ev l r hit callee arg route sent called
        pure a
      | _ => throw (IO.userError "registration did not get a callback reply")
    | _ => throw (IO.userError "missing handoff")
  | _ => throw (IO.userError "missing callback")

def main : IO Unit := do
  for exit in [Exit.normal, .callbackThrow, .suffixThrow] do
    let (source, candidate) := programs exit
    let .ok checked := checkMoveSchedule [] source candidate
      | throw (IO.userError "the ordered move failed")
    let callback ← witness source candidate checked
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
      let t ← match Machine.runProgram host [] 32 p with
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
