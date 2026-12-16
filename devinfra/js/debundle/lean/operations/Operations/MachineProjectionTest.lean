module

import Operations.StartupTransfer

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def promised : IO Unit := do
  let w := HostPremises.ecmascript.specialize World.probe
  have admitted : HostPromise.Worlds [.ecmascript] w := by
    intro p hp
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let p := Program.single [.decl .const "marker" (.num 1),
    .decl .var "saved" (.get (.prim (.globalRef "Object") []) (.str "defineProperty"))]
  let q := { p with modules := p.modules.map fun m => { m with body := m.body.reverse } }
  let left := (← IO.ofExcept (checkLink p)).forWorld w []
  let right := (← IO.ofExcept (checkLink q)).forWorld w []
  let _ ← IO.ofExcept (beforeTransfer admitted left right 40 none fun _ _ _ _ =>
    .error "startup failed to use its host evidence")
  let linked := left.linked
  let s := left.ready
  let us := unitsOf linked
  let accepts := fun contract n =>
    (MachineExchange.checkSchedule? us us.reverse n s (contract := contract)).isSome
  unless accepts (.admitted admitted) 40 do throw (IO.userError "promised capture")
  if accepts .empty 40 || accepts (.admitted admitted) 0 then
    throw (IO.userError "capture without evidence or without fuel")

private def fields : IO Unit := do
  let get := Expr.get (.var "alias") (.str "label")
  let p := Program.single [
    .decl .const "options" (.obj [.init (.str "label") (.num 1)]),
    .decl .const "alias" (.var "options"),
    .decl .const "spacing" (.num 3),
    .decl .const "label" get,
    .decl .const "threshold" (.binary .mul (.num 2) (.var "spacing"))]
  let .ok linked s := link p (initialState World.probe p.regions []) | throw (IO.userError "link fields")
  let [record, alias, spacing, label, threshold] := unitsOf linked | throw (IO.userError "field schedule")
  let pre := [record, alias, spacing]
  let accepts := fun prior peer =>
    (MachineExchange.checkSchedule? (prior ++ [label, peer]) (prior ++ [peer, label]) 64 s).isSome
  unless accepts pre threshold do throw (IO.userError "missing reached alias")
  if accepts [record, spacing] threshold then throw (IO.userError "accepted TDZ read")
  let write : LinkedUnit := (threshold.id,
    .expr (.assign (.member (.var "options") (.str "label")) (.num 4)), threshold.env)
  if accepts pre write then throw (IO.userError "crossed an aliased property write")
  let getter := Func.mk (.fixed "") .normal false [] [.throw (.num 5)]
  let abrupt : LinkedUnit := (record.id, .decl .const "options" (.obj [.getter (.str "label") getter]), record.env)
  if accepts [abrupt, alias, spacing] threshold then throw (IO.userError "projected throwing getter")

public def main : IO Unit := do
  promised
  fields
