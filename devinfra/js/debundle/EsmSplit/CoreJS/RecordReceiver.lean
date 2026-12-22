module

public import EsmSplit.CoreJS.FactoryScope
public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
public import EsmSplit.CoreJS.PrefixReadShape

public section

/-! Choose the receiver and any factory descriptor before evaluating a
prefix. The incoming edges suggest an exclusion set; the linked state
must still pass the access check. -/

namespace CoreJS.PrefixProjection

open LinkedBehavior in
/-- The receiver read by a linked initializer and the linked closure of the
regions permitted to execute while preserving its binding and properties. -/
structure RecordReceiver (ready : State World.probe) where
  cell : Addr
  binding : Binding
  bound : ready.cellAt cell = some binding
  allowed : Nat → Bool
  closed : Access [] (fun node => allowed node.addr.region = true) ready
  factory : Option FactoryBinding
  factoryAtLink : FactoryAt factory ready

private abbrev Edges := Std.HashMap Nat (Std.HashSet Nat)
private abbrev KnownFactory (ready : State World.probe) := (f : FactoryBinding) ×' PLift (f.Holds ready)

private def addCaptures (edges : Edges) (u : LinkedUnit) : Edges := Id.run do
  let mut result := edges
  for node in (u.env.capture u.stmt.free).nodes do
    if node.addr.region != u.id + 1 then
      result := result.insert node.addr.region ((result.getD node.addr.region {}).insert (u.id + 1))
  return result

/-- Facts accumulated strictly before the current row. Call edges are indexed
by the linked callee cell, and factory uses by the receiver cell. -/
private structure Prefix (ready : State World.probe) where
  edges : Edges
  calls : Std.HashMap Addr Edges := {}
  uses : Std.HashMap Addr (List (KnownFactory ready)) := {}

private def Prefix.observe (pre : Prefix ready) (u : LinkedUnit) : Prefix ready := Id.run do
  let derives := match u.stmt with
    | .decl .let_ _ (.derived _ _ (.var _) members _) => plainClassMembers members
    | _ => false
  let edges := if derives || (u.stmt.allocs.isSome && !u.stmt.inert) then addCaptures pre.edges u else pre.edges
  let some (args, known) := FactoryBinding.callSite? ready u | return { pre with edges }
  let callee := known.1.cell
  let calls := pre.calls.insert callee (addCaptures (pre.calls.getD callee {}) u)
  let mut uses := pre.uses
  for c in args do
    let previous := uses.getD c []
    unless previous.any (fun k => k.1.cell == callee) do
      uses := uses.insert c (known :: previous)
  return { edges, calls, uses }

private def mergeEdges (edges extra : Edges) : Edges :=
  extra.fold (fun acc key owners => acc.insert key ((acc.getD key {}).union owners)) edges

open LinkedBehavior in
private def receiverFor? (ready : State World.probe) (edges : Edges)
    (c : Addr) (b : Binding) (bound : ready.cellAt c = some b)
    (factory : Option FactoryBinding) (known : FactoryAt factory ready) : Option (RecordReceiver ready) := do
  let excluded := incomingRegionClosure edges c.region
  let factoryRegions := factory.map fun f =>
    (incomingRegionClosure edges f.cell.region, incomingRegionClosure edges f.addr.region)
  let allowed := fun r => !excluded.contains r &&
    !(factoryRegions.any fun regions => regions.1.contains r || regions.2.contains r)
  guard (allowed 0)
  if closed : accessOk ready [] (fun node => allowed node.addr.region) = true then
    return ⟨c, b, bound, allowed, accessOk_sound closed, factory, known⟩
  none

private def Prefix.facts (pre : Prefix ready) (u : LinkedUnit) : List (RecordReceiver ready) := Id.run do
  let .decl _ _ e := u.stmt | return []
  unless memberRead e || nestedReads e do return []
  let [name] := e.free.eraseDups | return []
  let some c := u.env.vars.lookup name | return []
  match bound : ready.cellAt c with
  | none => return []
  | some binding =>
    let direct := receiverFor? ready pre.edges c binding bound none trivial
    let fromCalls := (pre.uses.getD c []).filterMap fun ⟨f, ⟨known⟩⟩ =>
      receiverFor? ready (mergeEdges pre.edges (pre.calls.getD f.cell {})) c binding bound (some f) known
    return direct.toList ++ fromCalls

/-- Add the later member of each inversion in this linked order. The reverse
walk adds the other member. Missing IDs remain for the schedule diagnostic. -/
private def addCrossings (ids : Std.HashSet Nat) (units other : List LinkedUnit) : Std.HashSet Nat := Id.run do
  let mut positions : Std.HashMap Nat Nat := {}
  for (u, i) in other.zipIdx do positions := positions.insert u.id i
  let mut high := 0
  let mut result := ids
  for u in units do
    if let some i := positions[u.id]? then
      if i < high then result := result.insert u.id
      high := max high i
  return result

def crossingIds (left right : List LinkedUnit) : Std.HashSet Nat :=
  addCrossings (addCrossings {} left right) right left

open LinkedBehavior in
/-- Prepare a receiver only at its actual read. Each side observes its own
linked rows in order. No later call can justify an earlier read. -/
def receiverFacts (ready : State World.probe) (incoming : Thunk (Option (IncomingRegions ready)))
    (units : List LinkedUnit) (crossings : Std.HashSet Nat) : List (RecordReceiver ready) := Id.run do
  let mut pre : Prefix ready := { edges := (incoming.get.map (·.incoming)).getD {} }
  let mut facts := #[]
  for u in units do
    if crossings.contains u.id then
      for fact in pre.facts u do facts := facts.push fact
    pre := pre.observe u
  return facts.toList

end CoreJS.PrefixProjection
