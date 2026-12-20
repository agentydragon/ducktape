module

import EsmSplit.CoreJS.Machine.Machine
meta import EsmSplit.CoreJS.Machine.Machine

open CoreJS

private def cell : Addr := ⟨1, 0⟩
private def env : Env := { vars := [("self", cell)], this := .undef }

/-- Two declarations: seed the binding, then call the identity function with
either the self fallback or its proposed replacement. Observe the binding. -/
private def run (seed argument : Expr) : Res World.probe Unit := Id.run do
  let ready := { initialState World.probe 1 [] with cells := #[#[], #[⟨some .undef, true⟩]] }
  let identity : Func := .mk (.fixed "") .arrow false ["arg"] [.ret (.var "arg")]
  let units : List LinkedUnit := [
    (0, .decl .var "self" seed, env),
    (0, .decl .var "self" (.call (.func identity) [argument]), env)]
  return Machine.runUnits 32 units ready

private def observed (seed argument : Expr) : Option Val := Id.run do
  let .ok () final := run seed argument | return none
  return (final.cellAt cell).bind (·.value)

private def originalArg : Expr := .logical .or (.var "self") (.bool false)
private def paddedArg : Expr := .seq .undef (.bool false)

#guard observed .undef originalArg == some (.bool false)
#guard observed .undef paddedArg == some (.bool false)
#guard observed (.bool true) originalArg == some (.bool true)
#guard observed (.bool true) paddedArg == some (.bool false)

public def main : IO Unit := do
  let fallback := Expr.var "missing"
  let original := Expr.logical .or (.var "self") fallback
  let padded := Expr.seq .undef fallback
  unless observed (.bool true) original == some (.bool true) do
    throw (IO.userError "a truthy binding must skip the missing name")
  for (seed, argument, expected) in [(Expr.undef, original, Val.undef), (.undef, padded, .undef),
      (.bool true, padded, .bool true)] do
    let .throw (.error .reference _) state := run seed argument | throw (IO.userError "expected a missing name")
    unless (state.cellAt cell).bind Binding.value == some expected do
      throw (IO.userError "the failed initializer overwrote the binding")
