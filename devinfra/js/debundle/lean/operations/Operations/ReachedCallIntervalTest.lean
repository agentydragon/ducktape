module

import Operations.AlignedScalarFixture
import Operations.LiteralView
import Operations.ReachedCallInterval

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def check (pair : CheckedProbePair p q) (slot : Nat) :=
  CommonValidator.checkView pair fun prep => do
    let .guarded summary ← LiteralView.choose prep (fun _ => return ReachedCallInterval.prepareAt prep slot)
      | throw "unexpected literal view"
    return .guarded summary

private def observe (p : Program) (expected : Float) : Except String Unit := do
  let l ← checkLink p
  let rows := unitsOf l.linked
  let some snap := rows.find? (·.id == 40) | throw "missing snapshot"
  let some cell := snap.env.vars.lookup "snapshot" | throw "missing binding"
  for run in [runUnits 128, Machine.runUnits 128] do
    let .ok () s := run rows l.ready | throw "startup failed"
    unless (s.cellAt cell).bind Binding.value == some (.num expected) do throw "wrong snapshot"

private def fixture (writer : Bool) : Except String Unit := do
  let body := if writer then "x += 1; return 42;" else "return x;"
  let start := "let x = 0; function read() {" ++ body ++ "}"
  let snap := "const snapshot = x;"
  let peers := "const a = 1; const b = 2;"
  let call := "const result = read();"
  let program := fun ids text => AlignedScalarFixture.decode
    [("main.mjs", [81,3] ++ ids ++ [4], start ++ text ++ "const tail = 9;")]
  let src ← program [40,19,5,105] (snap ++ peers ++ call)
  let safe ← program [40,105,19,5] (snap ++ call ++ peers)
  let early ← program [105,40,19,5] (call ++ snap ++ peers)
  let pair ← checkProbePair src safe
  -- Dense slot 5 holds occurrence 105. Occurrence 5 is a different row.
  let cert ← check pair 5
  have _eval := (cert.exactLayout []).allOutcomes
  have _machine := cert.checkpoint World.probe []
  let .error _ := check pair 105 | throw "accepted occurrence ID as slot"
  observe src 0
  observe safe 0
  let advanced ← checkProbePair src early
  if writer then
    let .error "conflicting schedule" := check advanced 5 | throw "crossed a captured write"
    observe early 1
  else
    discard <| check advanced 5
    observe early 0

public def main : IO Unit := do
  IO.ofExcept (fixture false)
  IO.ofExcept (fixture true)
