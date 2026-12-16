module

import Operations.MachineExchange
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Exercise the machine certificate directly at the reached prefix, including
the stored reader, without the startup transfer fallback. -/
private def check (source : String) (expected : Bool) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨admitted⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) [.ecmascript])
  let link := (← IO.ofExcept (checkLink graph.installed)).forWorld world []
  let us := OrderedMachine.active link
  let item :: aux :: pre := us.reverse | throw (IO.userError "missing initializer pair")
  let moved := pre.reverse ++ [item, aux]
  for (xs, ys) in [(us, moved), (moved, us)] do
    let result := MachineExchange.checkSchedule? xs ys 248 link.ready (contract := .admitted admitted)
    unless result.isSome == expected do
      throw (IO.userError s!"wrong constructor exchange (expected {expected}): {source}")
    if (MachineExchange.checkSchedule? xs ys 248 link.ready).isSome then
      throw (IO.userError s!"accepted without a constructor contract: {source}")

public def main : IO Unit := do
  let reader := "var box = {read: () => item}; "
  let factory := "function build(s) { return new RegExp(s); } "
  let direct := "var aux = new RegExp('x'); "
  let invoke := "var aux = build('x'); "
  let marker := "var item = /tag/; export {box, aux, item};"
  check (direct ++ "var item = new RegExp('tag'); export {aux, item};") true
  check (reader ++ direct ++ marker) true
  for value in ["/tag/", "7", "{tag: 1}"] do
    check (factory ++ reader ++ invoke ++ "var item = " ++ value ++ "; export {box, aux, item};") true
  check (reader ++ "var aux = new RegExp(box.read()); " ++ marker) false
  check (factory ++ reader ++ "build = () => box.read(); " ++ invoke ++ marker) false
  check ("function RegExp() { throw box; } " ++ factory ++ reader ++ invoke ++ marker) false
