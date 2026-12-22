module

import Operations.Machine.IntrinsicBudget
import EsmSplit.CoreJS.Modules.LinkWorld

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations.MachineIntrinsicBudget

public def main : IO Unit := do
  let capture := Expr.get (.prim (.globalRef "Object") []) (.str "defineProperty")
  let p := Program.single [.decl .const "marker" (.num 1), .decl .var "saved" capture]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [_, u] := unitsOf linked | throw (IO.userError "schedule")
  let some found := capture? [.ecmascript] ready u.env "saved" capture
    | throw (IO.userError "missing direct read")
  unless found.source.cost + 3 == 10 do throw (IO.userError "wrong threshold")
  let w := HostPremises.ecmascript.specialize World.probe
  let run := fun fuel => CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w [] ready)
  let .fuel := run 9 | throw (IO.userError "finished before stop")
  let .ok .normal done := run 10 | throw (IO.userError "failed at threshold")
  let some ⟨some (.host Object.definePropertyHandle), true⟩ := done.cellAt found.dest
    | throw (IO.userError "method identity or writable cell lost")
  let missing := {ready with cells := #[]}
  if (capture? [.ecmascript] missing u.env "saved" capture .const).isSome ||
      (capture? [] ready u.env "saved" capture).isSome ||
      (capture? [.ecmascript] ready u.env "marker" capture).isSome ||
      (capture? [.ecmascript] ready u.env "saved" (.call capture [])).isSome then
    throw (IO.userError "accepted missing promise, invalid destination or call")
