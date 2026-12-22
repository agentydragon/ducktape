module

import Operations.Machine.Compose
import Operations.Machine.Test.RegExpExchange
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
  let script := ExchangeScript.scriptFor (us ++ [tail]) (vs ++ [tail])
  let plan := Thunk.mk fun _ => script
  let ps := [HostPromise.ecmascript]
  let w := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨hw⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) ps)
  let .ok () reached := Machine.runUnits 27 [box] s | throw (IO.userError "reader failed")
  for start in [s, reached] do
    unless (Compose.compareFor? (worlds := HostPromise.Worlds ps) ps (fun _ hw => hw) start (us ++ [tail]) (vs ++ [tail])).isSome do
      throw (IO.userError "factory exchange changed the suffix run")
    let some ⟨swap⟩ := MachineRegExp.factorySwap? ps start us vs plan
      | throw (IO.userError "lost factory exchange")
    let ready := linkState w [] start
    have _machine := swap.machine w hw []
    for n in [:29] do
      for rows in [us,vs] do
        match Machine.runUnits n rows ready with
        | .fuel => unless n < 27 do throw (IO.userError "machine exhausted at 27")
        | .ok () _ => unless n ≥ 27 do throw (IO.userError "machine finished early")
        | _ => throw (IO.userError "unexpected machine result")
  let some src := call.env.vars.lookup "build" | throw (IO.userError "missing factory cell")
  let .ok fn _ := readVar box.env "box" reached | throw (IO.userError "missing reader object")
  unless (MachineRegExp.resolveFactory? ps s (some (box.id+1)) (some (lit.id+1)) reached call).isSome do
    throw (IO.userError "lost factory exchange after a preserving prefix")
  let replaced := reached.assign src fn
  if (MachineRegExp.factorySwap? ps replaced us vs plan).isSome then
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
  unless (Compose.compareFor? (worlds := HostPromise.Worlds ps) ps (fun _ hw => hw) s before after).isSome do
    throw (IO.userError "expected matching machine budgets for the aliased parameter")
  if (MachineRegExp.factorySwap? ps s before after plan).isSome then
    throw (IO.userError "used the parameter allocation to initialize the destination")
