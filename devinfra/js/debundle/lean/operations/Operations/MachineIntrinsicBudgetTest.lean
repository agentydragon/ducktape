module

import Operations.MachineIntrinsicBudget

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations.MachineIntrinsicBudget

public def main : IO Unit := do
  let capture := Expr.get (.prim (.globalRef "Object") []) (.str "defineProperty")
  let p := Program.single [.decl .const "marker" (.num 1), .decl .var "saved" capture]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [_, u] := unitsOf linked | throw (IO.userError "schedule")
  let some found := capture? [.ecmascript] ready u.id u.env "saved" capture
    | throw (IO.userError "missing direct read budget")
  unless found.budget.threshold == 10 do throw (IO.userError "wrong threshold")
  let w := HostPremises.ecmascript.specialize World.probe
  let run := fun fuel => CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w [] ready)
  let .fuel := run 9 | throw (IO.userError "finished before stop")
  let .ok .normal done := run 10 | throw (IO.userError "failed at threshold")
  for cell in [done.cellAt found.dest, found.budget.next.cellAt found.dest] do
    let some ⟨some (.host Object.definePropertyHandle), true⟩ := cell
      | throw (IO.userError "method identity or writable cell lost")
  if (capture? [] ready u.id u.env "saved" capture).isSome ||
      (capture? [.ecmascript] ready u.id u.env "marker" capture).isSome ||
      (capture? [.ecmascript] ready u.id u.env "saved" (.call capture [])).isSome then
    throw (IO.userError "accepted missing promise, uninitialized destination or call")
