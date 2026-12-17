module

import Operations.MachineStringAppendPlacement

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- One row on either side of the changed window checks prefix and suffix
reuse. The closure captures the binding being initialized without reading it. -/
public def main : IO Unit := do
  let seed := Stmt.decl .let_ "text" (.str "a")
  let append := Stmt.expr (.assignOp (.var "text") .add (.str (.text "b")))
  let read := Stmt.decl .const "read" (.func (.mk (.fixed "") .arrow false [] [.ret (.var "text")]))
  let p := Program.single [.decl .const "before" (.str ""), seed, append, read, .decl .const "after" (.str "")]
  let link ← IO.ofExcept (checkLink p)
  let [head, init, write, pivot, tail] := unitsOf link.linked | throw (IO.userError "missing window")
  let us := [head, init, write, pivot, tail]
  let vs := [head, pivot, init, write, tail]
  let plan := Thunk.mk fun _ => some [2,1]
  let some comparison := MachineStringAppendPlacement.check? link.ready us vs plan |
    throw (IO.userError "valid insertion refused")
  let .window _ := comparison.proof | throw (IO.userError "rescanned both complete schedules")
  let .ok () source := Machine.runUnits 8 us link.ready | throw (IO.userError "source did not return")
  let .ok () target := Machine.runUnits 8 vs link.ready | throw (IO.userError "target did not return")
  let some cell := write.env.vars.lookup "text" | throw (IO.userError "unlinked text")
  unless (StateMatch.probe source target).isSome &&
      source.cellAt cell == some ⟨some (.str (.text "ab")), true⟩ do
    throw (IO.userError "changed complete state or append value")
  for n in [0, 1, 7] do
    for units in [us,vs] do
      let .fuel := Machine.runUnits n units link.ready | throw (IO.userError "lost short bound")
  let stale : LinkedUnit := (tail.id, .decl .const "after" (.str "different"), tail.env)
  if (MachineStringAppendPlacement.check? link.ready us [head,pivot,init,write,stale] plan).isSome then
    throw (IO.userError "accepted changed tail")
