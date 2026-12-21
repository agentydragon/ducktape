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
    (results : Array Result) (changed : Array Nat) : Array Result := Id.run do
  if changed.isEmpty then return results
  let mut indices := changed
  let mut slots : Std.HashMap Nat Nat := {}
  for (i, k) in changed.zipIdx do slots := slots.insert i k
  for k in [:entities.size] do
    let some i := indices[k]? | break
    for j in edges[i]! do
      unless slots.contains j do
        slots := slots.insert j indices.size
        indices := indices.push j
  if indices.size == entities.size then return Resolution.settle entities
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
  return next

/-- Settle ordinary entities and replay deferred entities as their anchors
become available. `resolveAnchor` classifies a name in the deferred entity's
context; for projected exports it should use `Resolution.settled`. `replay` binds
the exact saved pattern and returns its candidate rows. -/
def settleWithEntities (initial : Array Entity) (deferred : Array Entry)
    (resolveAnchor : Nat → String → Array Result → Option String)
    (replay : Nat → List (String × String) → Except String (Array Row)) :
    Except String (Array Entity × Array Result) := do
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
  let mut pending := deferred
  let edges := Thunk.mk fun _ => neighbors initial
  let mut results := Resolution.settle entities
  let mut failures : Array (Nat × String) := #[]
  for _ in [0:deferred.size + 1] do
    let mut ready : Array (Entry × List (String × String)) := #[]
    let mut waiting := #[]
    for entry in pending do
      let mut bindings := #[]
      let mut complete := true
      for anchor in entry.anchors do
        match resolveAnchor entry.entityIndex anchor results with
        | some binding => bindings := bindings.push (anchor, binding)
        | none => complete := false
      if complete then ready := ready.push (entry, bindings.toList)
      else waiting := waiting.push entry
    pending := waiting
    if ready.isEmpty then break
    let mut changed := #[]
    for (entry, bindings) in ready do
      match replay entry.entityIndex bindings with
      | .ok rows =>
        changed := changed.push entry.entityIndex
        let entity := entities[entry.entityIndex]!
        entities := entities.set! entry.entityIndex { entity with rows }
      | .error why =>
        failures := failures.push (entry.entityIndex, why)
    results := refresh edges.get entities results changed

  for entry in pending do
    failures := failures.push (entry.entityIndex,
      s!"AST_CONTAINS_BINDING anchors {reprStr entry.anchors} did not settle")
  for (entityIndex, why) in failures do
    results := results.set! entityIndex (.error (.invalid why))
  return (entities, results)

def settle (initial : Array Entity) (deferred : Array Entry)
    (resolveAnchor : Nat → String → Array Result → Option String)
    (replay : Nat → List (String × String) → Except String (Array Row)) :
    Except String (Array Result) :=
  (settleWithEntities initial deferred resolveAnchor replay).map Prod.snd

end Selector.Deferred

end
