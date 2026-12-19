module

import Operations.AlignedScalarFixture
import Operations.ReachedPeers

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations ReachedPeers

private def check (writes : Bool) : Except String Unit := do
  let body := if writes then "counter += 1; return 42;" else "return counter;"
  let text := "let counter = 0; function read() {" ++ body ++
    "} const snapshot = counter; const marker = 1; const result = read();"
  let p ← AlignedScalarFixture.decode [("main.mjs", [81,3,40,19,105], text)]
  let l ← checkLink p
  let [seed, hoist, snap, mark, call] := unitsOf l.linked | throw "wrong number of rows"
  let some init := frame? l.ready call seed | throw "missing seed"
  let some idle := frame? init.next call hoist | throw "missing hoist"
  let some snapshot := frame? idle.next call snap | throw "missing snapshot"
  let some marker := frame? snapshot.next call mark | throw "missing marker"
  let some c := call? marker.next call | throw "unreached call"
  let .error "crossed an opaque prefix row" := idle.cross c.fx | throw "crossed hoist"
  let .error "call footprint changed" := marker.cross none | throw "accepted stale effects"
  let ⟨_law⟩ ← marker.cross c.fx
  if writes then
    let .error "writer needs a literal peer" := snapshot.cross c.fx | throw "crossed captured read"
  else
    let ⟨_law⟩ ← snapshot.cross c.fx
  for run in [runUnits 128, Machine.runUnits 128] do
    let .ok () reached := run [seed, hoist, snap, mark] l.ready | throw "unreached prefix"
    let some ⟨_⟩ := StateMatch.probe reached marker.next | throw "wrong saved prefix state"

public def main : IO Unit := do
  IO.ofExcept (check false)
  IO.ofExcept (check true)
