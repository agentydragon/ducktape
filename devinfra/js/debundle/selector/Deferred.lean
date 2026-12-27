module

public import Selector.Resolution

@[expose] public section

/-!
# Deferred selector candidate replay

Some selector predicates need an export binding before the matcher can run.
Keep an empty-rows placeholder at the entity's stable index, settle ordinary
entities, replay every deferred entity whose named anchors have settled, then
settle again. A caller supplies anchor classification and matcher replay so
this module does not depend on source projection details.
-/

namespace Selector.Deferred

open Selector.Resolution

structure Entry where
  entityIndex : Nat
  anchors : Array String
  deriving Repr, BEq, Inhabited

def uniqueStrings (values : Array String) : Bool := Id.run do
  let mut seen : Std.HashSet String := {}
  for value in values do
    if seen.contains value then return false
    seen := seen.insert value
  return true

/-- Narrowing reads a snapshot of all projected references. Recompute
both ends of each affected edge: even an export which is eventually
rejected may have constrained another entity in an earlier round. -/
def neighbors (entities : Array Entity) : Array (Array Nat) := Id.run do
  let mut edges := Array.replicate entities.size #[]
  for (entity, i) in entities.zipIdx do
    for ref in entity.references do
      if let .projected j _ := ref.referent then
        if j < entities.size then
          edges := edges.modify i (·.push j)
          edges := edges.modify j (·.push i)
  return edges

def refresh (edges : Array (Array Nat)) (entities : Array Entity)
    (results : Array Result) (changed : Array Nat) : Array Result × Array Nat := Id.run do
  if changed.isEmpty then return (results, #[])
  let mut indices := changed
  let mut slots : Std.HashMap Nat Nat := {}
  for (i, k) in changed.zipIdx do slots := slots.insert i k
  for k in [:entities.size] do
    let some i := indices[k]? | break
    for j in edges[i]! do
      unless slots.contains j do
        slots := slots.insert j indices.size
        indices := indices.push j
  if indices.size == entities.size then return (Resolution.settle entities, indices)
  let affected := indices.map fun i =>
    let e := entities[i]!
    let refs := e.references.map fun ref =>
      match ref.referent with
      | .projected j pos => { ref with referent := .projected (slots.getD j indices.size) pos }
      | _ => ref
    { e with references := refs }
  let mut next := results
  for (i, result) in indices.zip (Resolution.settle affected) do
    next := next.set! i result
  return (next, indices)

/-- Settle ordinary entities and replay deferred entities as their anchors
become available. `resolveAnchor` classifies a name in the deferred entity's
context once. A projected export watches its target entity. `replay` binds
the exact saved pattern and can return evidence for an empty replay.
Keep that evidence separate from every narrowing step. -/
def settleWithEvidence (initial : Array Entity) (deferred : Array Entry)
    (resolveAnchor : Nat → String → Referent)
    (replay : Nat → List (String × String) → Except String (Array Row × Option α)) :
    Except String ((Array Entity × Array Result) × Std.HashMap Nat α) := do
  let mut seen : Std.HashSet Nat := {}
  for entry in deferred do
    if entry.entityIndex >= initial.size then
      throw s!"deferred selector entity index {entry.entityIndex} is outside the entity table"
    if seen.contains entry.entityIndex then
      throw s!"multiple deferred selector entries for entity {entry.entityIndex}"
    seen := seen.insert entry.entityIndex
    if entry.anchors.isEmpty || !uniqueStrings entry.anchors then
      throw s!"deferred selector entity {entry.entityIndex} has no anchors or repeats an anchor"

  let mut entities := initial
  let mut misses := ({} : Std.HashMap Nat α)
  let edges := Thunk.mk fun _ => neighbors initial
  let mut results := Resolution.settle entities
  let mut failures : Array (Nat × String) := #[]
  let anchors := deferred.map fun entry =>
    entry.anchors.map fun name => (name, resolveAnchor entry.entityIndex name)
  let mut pending := Array.range deferred.size
  let mut waiting : Std.HashMap Nat (Array Nat) := {}
  let mut remaining := seen
  for _ in [0:deferred.size + 1] do
    if pending.isEmpty then break
    let mut changed := #[]
    -- One subscription suffices: no other change can complete the
    -- entry until this blocker moves. Re-read all its inputs on wakeup.
    for k in pending do
      let entry := deferred[k]!
      let mut bindings := #[]
      for (name, ref) in anchors[k]! do
        match ref with
        | .fixed binding => bindings := bindings.push (name, binding)
        | .unprojected => break
        | .projected target pos =>
          if let some binding := Resolution.settled results target pos then
            bindings := bindings.push (name, binding)
          else
            waiting := waiting.insert target ((waiting.getD target #[]).push k)
            break
      if bindings.size != entry.anchors.size then continue
      remaining := remaining.erase entry.entityIndex
      match replay entry.entityIndex bindings.toList with
      | .ok (rows, evidence) =>
        if rows.isEmpty then
          if let some miss := evidence then misses := misses.insert entry.entityIndex miss
        changed := changed.push entry.entityIndex
        entities := entities.modify entry.entityIndex fun e => { e with rows }
      | .error why =>
        failures := failures.push (entry.entityIndex, why)
    if changed.isEmpty then break
    -- Publish the whole wave before waking anyone, including subscribers
    -- of projected neighbors whose rows changed indirectly.
    let (next, affected) := refresh edges.get entities results changed
    results := next
    pending := #[]
    for i in affected do
      if let some entries := waiting[i]? then
        pending := pending ++ entries
        waiting := waiting.erase i

  for entry in deferred do
    if remaining.contains entry.entityIndex then
      failures := failures.push (entry.entityIndex,
        s!"AST_CONTAINS_BINDING anchors {reprStr entry.anchors} did not settle")
  for (entityIndex, why) in failures do
    results := results.set! entityIndex (.error (.invalid why))
  return ((entities, results), misses)

def settleWithEntities (initial : Array Entity) (deferred : Array Entry)
    (resolveAnchor : Nat → String → Referent)
    (replay : Nat → List (String × String) → Except String (Array Row)) :
    Except String (Array Entity × Array Result) :=
  (settleWithEvidence initial deferred resolveAnchor fun i bindings => do
    return (← replay i bindings, (none : Option Unit))).map Prod.fst

def settle (initial : Array Entity) (deferred : Array Entry)
    (resolveAnchor : Nat → String → Referent)
    (replay : Nat → List (String × String) → Except String (Array Row)) :
    Except String (Array Result) :=
  (settleWithEntities initial deferred resolveAnchor replay).map Prod.snd

end Selector.Deferred

end
