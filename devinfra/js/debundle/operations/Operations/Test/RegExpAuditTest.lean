module

import Operations.Machine.Compose
import Operations.Machine.Test.RegExpExchange
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- The reader has already published a live object. Redirecting both copies
of the constructor row to its cell preserves the permutation and the costs,
but the exchange would now write outside the constructor's region. -/
private def checkAfterReader : IO Unit := do
  let reader := Expr.func (.mk (.fixed "") .arrow false [] [.ret (.var "item")])
  let p := Program.single [
    .decl .var "box" (.obj [.init (.str "read") reader]),
    .decl .var "aux" (.new (.prim (.globalRef "RegExp") []) [.str "x"]),
    .decl .var "item" (.regexp ⟨"tag", ""⟩)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing reader link")
  let [box,ctor,lit] := unitsOf linked | throw (IO.userError "missing reader rows")
  let .ok () reached := Machine.runUnits 12 [box] s | throw (IO.userError "reader failed")
  let some dest := box.env.vars.lookup "box" | throw (IO.userError "no reader cell")
  let some ⟨some (.obj _), true⟩ := reached.cellAt dest | throw (IO.userError "reader not published")
  let ps := [HostPromise.ecmascript]
  let plan := Thunk.mk fun _ => some [0]
  let swap := fun promises u => MachineRegExp.directSwap? promises reached [u,lit] [lit,u] plan
  unless (swap ps ctor).isSome do throw (IO.userError "lost constructor after the reader")
  let redirected : LinkedUnit := (ctor.id, ctor.stmt,
    {ctor.env with vars := ("aux", dest) :: ctor.env.vars.filter (·.1 != "aux")})
  unless (MachineRegExp.direct? ps reached redirected).isSome do
    throw (IO.userError "redirected row did not target a writable binding")
  if (swap ps redirected).isSome then throw (IO.userError "accepted a write to the reader cell")
  let ⟨filtered, _⟩ := HostPromise.withoutReads [.binding "RegExp"] ps
  if (swap filtered ctor).isSome then throw (IO.userError "reused a removed constructor observation")

public def main : IO Unit := do
  checkAfterReader
  let p := Program.single [
    .decl .var "aux" (.new (.prim (.globalRef "RegExp") []) [.str "x"]),
    .decl .var "item" (.regexp ⟨"tag", ""⟩),
    .decl .const "tail" (.num 9)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing RegExp link")
  let [ctor, lit, tail] := unitsOf linked | throw (IO.userError "missing RegExp rows")
  let ps := [HostPromise.ecmascript]
  let .ok data := regexpConstructorData [.str "x"] | throw (IO.userError "invalid fixture")
  let substitute : LinkedUnit := (ctor.id, .decl .var "aux" (.seq .undef (.seq .undef (.regexp data))), ctor.env)
  if (MachineExchange.checkOrdered [ctor] [substitute]).isOk then
    throw (IO.userError "empty script accepted a different constructor initializer")
  if (MachineRegExp.directSwap? ps s [ctor, lit] [lit, substitute] (Thunk.mk fun _ => some [0])).isSome then
    throw (IO.userError "crossing accepted a substitute for the original constructor")
  let w := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨hw⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) ps)
  let ready := linkState w [] s
  for us in [[ctor, lit], [lit, ctor]] do
    let vs := us.reverse
    let script := ExchangeScript.scriptFor (us ++ [tail]) (vs ++ [tail])
    unless script == some [0] do throw (IO.userError "suffix changed the adjacent swap script")
    unless (Compose.compareFor? (worlds := HostPromise.Worlds ps) ps (fun _ hw => hw) s (us ++ [tail]) (vs ++ [tail])).isSome do
      throw (IO.userError "lost the unchanged suffix")
    let some ⟨swap⟩ := MachineRegExp.directSwap? ps s us vs (Thunk.mk fun _ => script)
      | throw (IO.userError "lost the direct RegExp exchange")
    for n in [:15] do
      have _machine := swap.machine w hw [] n
      match Machine.runUnits n us ready with
      | .fuel => unless n < 14 do throw (IO.userError "machine stopped at fourteen ticks")
      | .ok () _ => unless n == 14 do throw (IO.userError "machine finished early")
      | _ => throw (IO.userError "unexpected machine result")
    if (MachineRegExp.directSwap? [] s us vs (Thunk.mk fun _ => script)).isSome then
      throw (IO.userError "accepted a native call without the effective promise")
    if (MachineRegExp.directSwap? ps s us vs (Thunk.mk fun _ => some [1])).isSome then
      throw (IO.userError "accepted an unrelated script")
  let changed : LinkedUnit := (lit.id, .decl .var "item" (.regexp ⟨"other", ""⟩), lit.env)
  let shadow : LinkedUnit := (ctor.id, .decl .var "aux" (.new (.var "RegExp") [.str "x"]), ctor.env)
  let plan := Thunk.mk fun _ => some [0]
  if (MachineRegExp.directSwap? ps s [ctor,lit] [changed,ctor] plan).isSome then
    throw (IO.userError "accepted a changed pattern")
  if (MachineRegExp.directSwap? ps s [shadow,lit] [lit,shadow] plan).isSome then
    throw (IO.userError "accepted a shadowed constructor")
  let ⟨filtered, _⟩ := HostPromise.withoutReads [.binding "RegExp"] ps
  if filtered.isEmpty || (MachineRegExp.directSwap? filtered s [ctor,lit] [lit,ctor] plan).isSome then
    throw (IO.userError "other startup facts authorized an overwritten constructor")
  let ⟨kept, valid⟩ := HostPromise.withoutReads [.binding "Object"] ps
  let some ⟨saved⟩ := MachineRegExp.directSwap? kept s [ctor,lit] [lit,ctor] plan
    | throw (IO.userError "unrelated write invalidated the constructor")
  have _machine := saved.machine w (valid w hw)
  let some dest := lit.env.vars.lookup "item" | throw (IO.userError "missing literal cell")
  let redirected : LinkedUnit := (ctor.id, ctor.stmt, {ctor.env with vars := ("aux", dest) :: ctor.env.vars})
  if (MachineRegExp.directSwap? ps s [ctor,lit] [lit,redirected] plan).isSome then
    throw (IO.userError "accepted a redirected constructor write")
