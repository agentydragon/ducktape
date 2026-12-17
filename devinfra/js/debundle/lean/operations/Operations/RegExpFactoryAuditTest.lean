module

import Operations.RegExpFactoryAudit
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let reader := Expr.func (.mk (.fixed "") .arrow false [] [.ret (.var "item")])
  let p := Program.single [
    .funDecl (RegExpFactory.factory (.fixed "build") false "s" none),
    .decl .var "box" (.obj [.init (.str "read") reader]),
    .decl .var "aux" (.call (.var "build") [.str "x"]),
    .decl .var "item" (.regexp ⟨"tag", ""⟩),
    .decl .const "tail" (.num 9)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing factory link")
  let [_, box, call, lit, tail] := unitsOf linked | throw (IO.userError "missing factory rows")
  let us := [call,lit]
  let vs := [lit,call]
  let script := ExactProjectedSwap.scriptFor (us ++ [tail]) (vs ++ [tail])
  let plan := Thunk.mk fun _ => script
  let ps := [HostPromise.ecmascript]
  let w := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨hw⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) ps)
  let .ok () reached := Machine.runUnits 27 [box] s | throw (IO.userError "reader failed")
  for start in [s, reached] do
    unless (StableRead.check ps start (us ++ [tail]) (vs ++ [tail]) script).isOk do
      throw (IO.userError "promoted a refused factory exchange")
    let some ⟨swap⟩ := MachineRegExp.factorySwap? ps start us vs plan
      | throw (IO.userError "lost factory exchange")
    let ready := linkState w [] start
    for n in [:28] do
      have _audit := swap.runs w hw [] n
      have _machine := swap.machine w hw [] n
      for rows in [us,vs] do
        match Machine.runUnits n rows ready with
        | .fuel => unless n < 27 do throw (IO.userError "machine exhausted at 27")
        | .ok () _ => unless n == 27 do throw (IO.userError "machine finished early")
        | _ => throw (IO.userError "unexpected machine result")
        match runUnits n rows ready with
        | .fuel => unless n < 8 do throw (IO.userError "evaluator exhausted at 8")
        | .ok () _ => unless n ≥ 8 do throw (IO.userError "evaluator finished early")
        | _ => throw (IO.userError "unexpected evaluator result")
  let some src := call.env.vars.lookup "build" | throw (IO.userError "missing factory cell")
  let .ok fn _ := readVar box.env "box" reached | throw (IO.userError "missing reader object")
  unless (RegExpFactory.check? ps s [box] call lit).isSome do
    throw (IO.userError "lost factory exchange after a preserving prefix")
  let replaced := reached.assign src fn
  if (RegExpFactory.check? ps replaced [] call lit).isSome ||
      (MachineRegExp.factorySwap? ps replaced us vs plan).isSome then
    throw (IO.userError "trusted the declaration after replacing the callee")
  if (MachineRegExp.factorySwap? [] reached us vs plan).isSome then
    throw (IO.userError "accepted a call without the native promise")
  if (MachineRegExp.factorySwap? ps reached us vs (Thunk.mk fun _ => some [1])).isSome then
    throw (IO.userError "accepted an unrelated swap script")
  -- Both orders can agree when the new parameter aliases a missing destination.
  let some cells := s.cells[call.id+1]? | throw (IO.userError "missing call region")
  let fresh : Addr := ⟨call.id+1, cells.size⟩
  let redirected : LinkedUnit := (call.id, call.stmt,
    {call.env with vars := ("aux", fresh) :: call.env.vars.filter (·.1 != "aux")})
  let before := [redirected,lit]
  let after := [lit,redirected]
  unless (MachineRegExp.compare? ps s before after).isSome do
    throw (IO.userError "expected matching machine budgets for the aliased parameter")
  if (RegExpFactory.check? ps s [] redirected lit).isSome then
    throw (IO.userError "old factory rule accepted a missing destination")
  if (MachineRegExp.factorySwap? ps s before after plan).isSome then
    throw (IO.userError "used the parameter allocation to initialize the destination")
