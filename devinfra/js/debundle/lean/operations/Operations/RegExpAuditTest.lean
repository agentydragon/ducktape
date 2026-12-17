module

import Operations.RegExpAudit
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let p := Program.single [
    .decl .var "aux" (.new (.prim (.globalRef "RegExp") []) [.str "x"]),
    .decl .var "item" (.regexp ⟨"tag", ""⟩),
    .decl .const "tail" (.num 9)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing RegExp link")
  let [ctor, lit, tail] := unitsOf linked | throw (IO.userError "missing RegExp rows")
  let ps := [HostPromise.ecmascript]
  let w := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨hw⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) ps)
  let ready := linkState w [] s
  for us in [[ctor, lit], [lit, ctor]] do
    let vs := us.reverse
    let script := ExactProjectedSwap.scriptFor (us ++ [tail]) (vs ++ [tail])
    unless script == some [0] do throw (IO.userError "suffix changed the adjacent swap script")
    unless (StableRead.check ps s (us ++ [tail]) (vs ++ [tail]) script).isOk do
      throw (IO.userError "promoted a refused projection")
    let some ⟨swap⟩ := MachineRegExp.directSwap? ps s us vs (Thunk.mk fun _ => script)
      | throw (IO.userError "lost the direct RegExp exchange")
    for n in [:15] do
      have _legacy := swap.runs w hw [] n
      have _machine := swap.machine w hw [] n
      match Machine.runUnits n us ready with
      | .fuel => unless n < 14 do throw (IO.userError "machine stopped at fourteen ticks")
      | .ok () _ => unless n == 14 do throw (IO.userError "machine finished early")
      | _ => throw (IO.userError "unexpected machine result")
      match runUnits n us ready with
      | .fuel => unless n < 4 do throw (IO.userError "audit stopped at four ticks")
      | .ok () _ => unless n ≥ 4 do throw (IO.userError "audit finished early")
      | _ => throw (IO.userError "unexpected audit result")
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
  have _audit := saved.runs w (valid w hw)
  have _machine := saved.machine w (valid w hw)
  let some dest := lit.env.vars.lookup "item" | throw (IO.userError "missing literal cell")
  let redirected : LinkedUnit := (ctor.id, ctor.stmt, {ctor.env with vars := ("aux", dest) :: ctor.env.vars})
  if (MachineRegExp.directSwap? ps s [ctor,lit] [lit,redirected] plan).isSome then
    throw (IO.userError "accepted a redirected constructor write")
