module

public import EsmSplit.Planner

/-! Command-line argument handling and translation checker diagnostics. -/

public section

namespace EsmSplit

/-- Remove the first `--name value` pair from command-line arguments. -/
def takeFlag (name : String) : List String → Option String × List String
  | a :: v :: rest =>
    if a == name then (some v, rest)
    else
      let (r, l) := takeFlag name (v :: rest);
      (r, a :: l)
  | l => (none, l)

/-- Evaluate a check and print how long it took. `lazyPure` makes sure the work happens between the clocks. -/
def timedCheck (label : String) (p : Unit → Bool) : IO Bool := do
  let t0 ← IO.monoMsNow
  let r ← IO.lazyPure p
  let dt := (← IO.monoMsNow) - t0
  IO.println s!"  {if r then "pass" else "FAIL"}  {label}  ({dt} ms)"
  (← IO.getStdout).flush
  return r

/-- Check the layout of the plan constructed from validated statement pairs. -/
def checkLayout (B : UnitSummaries) (P : ModulePlan) : IO Bool := do
  let unique ← timedCheck "UniqueDefs" fun _ => decide (UniqueDefs B)
  let closed ← timedCheck "ReadsClosed" fun _ => decide (ReadsClosed B)
  let rs :=
    [← timedCheck "Linkable" fun _ => decide (Linkable B P),
      ← timedCheck "ExportsUnique" fun _ => decide (ExportsUnique B P),
      ← timedCheck "Hygienic" fun _ => decide (Hygienic B P),
      ← timedCheck "AssignsHome" fun _ => decide (AssignsHome B P),
      ← timedCheck "Permutes" fun _ => decide (Permutes B P)]
  return unique && closed && rs.all id

/-- Why two statements conflict, as the bits of `UnitSummaries.conflictT`: 1 both touch the world, 2 `j` binds a name
`i` reads, 4 `i` binds a name `j` reads, 8 both bind a name. A pair conflicts if and only if some bit is set. -/
def conflictReasons (arr : Array UnitSummary) (tab : Array EsmSplit.NameSet) (i j : Nat) : Nat :=
  let a := arr.getD i default
  let b := arr.getD j default
  (if a.effect && b.effect then 1 else 0) +
    (if !b.hoisted && b.binds.any (tab.getD i ∅).contains then 2 else 0) +
    (if !a.hoisted && a.binds.any (tab.getD j ∅).contains then 4 else 0) +
    (if !a.hoisted && !b.hoisted && a.binds.any b.binds.contains then 8 else 0)

/-- Pairs of statements that conflict and that the plan runs in the opposite order from the bundle (what `OrderOk`
rejects): how many, five of them, and (if `all`) every one as `(runs first in the output, runs first in the bundle,
reasons)`. -/
def conflictInversions (B : UnitSummaries) (P : ModulePlan) (all : Bool := false) :
    Nat × Array (Nat × Nat) × Array (Nat × Nat × Nat) :=
  Id.run do
    let arr := B.toArray
    let tab := B.readsTab
    let ord := P.execOrder.toArray
    let mut count := 0
    let mut sample : Array (Nat × Nat) := #[]
    let mut every : Array (Nat × Nat × Nat) := #[]
    for x in [0:ord.size] do
      for y in [x + 1:ord.size] do
        let a := ord[x]!
        let b := ord[y]!
        if b < a && UnitSummaries.conflictT arr tab b a then
          count := count + 1
          if sample.size < 5 then
            sample := sample.push (a, b)
          if all then
            every := every.push (a, b, conflictReasons arr tab b a)
    return (count, sample, every)

end EsmSplit

end
