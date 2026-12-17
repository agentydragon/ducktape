module

import EsmSplit.CoreJS.LinkedStep
meta import EsmSplit.CoreJS.LinkedStep

open CoreJS

private def cell : Addr := ⟨1, 0⟩
private def env : Env := { vars := [("self", cell)], this := .undef }

/-- Two declarations: seed the binding, then call the identity function with
either the self fallback or its proposed replacement. Observe the binding. -/
private def observed (seed argument : Expr) : Option Val := Id.run do
  let ready := { initialState World.probe 1 [] with cells := #[#[], #[⟨some .undef, true⟩]] }
  let identity : Func := .mk (.fixed "") .arrow false ["arg"] [.ret (.var "arg")]
  let units : List LinkedUnit := [
    (0, .decl .var "self" seed, env),
    (0, .decl .var "self" (.call (.func identity) [argument]), env)]
  let .ok () final := runUnits 12 units ready | return none
  return (final.cellAt cell).bind (·.value)

private def originalArg : Expr := .logical .or (.var "self") (.bool false)
private def paddedArg : Expr := .seq .undef (.bool false)

#guard observed .undef originalArg == some (.bool false)
#guard observed .undef paddedArg == some (.bool false)
#guard observed (.bool true) originalArg == some (.bool true)
#guard observed (.bool true) paddedArg == some (.bool false)

public def main : IO Unit := pure ()
