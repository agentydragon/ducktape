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
  let mut seen := #[]
  for value in values do
    if seen.contains value then return false
    seen := seen.push value
  return true

/-- A binding is settled only when every surviving row has the same named
binding in the requested export position. -/
def settledBinding (results : Array Result) (entityIndex position : Nat) : Option String := do
  let .ok narrowed ← results[entityIndex]? | none
  let first ← narrowed.rows[0]?
  let binding ← (← first.places[position]?).binding
  if narrowed.rows.all (fun row => (row.places[position]?.bind (·.binding)) == some binding) then
    some binding
  else none

/-- Settle ordinary entities and replay deferred entities as their anchors
become available. `resolveAnchor` classifies a name in the deferred entity's
context; for projected exports it should use `settledBinding`. `replay` binds
the exact saved pattern and returns its candidate rows. -/
def settleWithEntities (initial : Array Entity) (deferred : Array Entry)
    (resolveAnchor : Nat → String → Array Result → Option String)
    (replay : Nat → List (String × String) → Except String (Array Row)) :
    Except String (Array Entity × Array Result) := do
  let mut seen := #[]
  for entry in deferred do
    if entry.entityIndex >= initial.size then
      throw s!"deferred selector entity index {entry.entityIndex} is outside the entity table"
    if seen.contains entry.entityIndex then
      throw s!"multiple deferred selector entries for entity {entry.entityIndex}"
    seen := seen.push entry.entityIndex
    if entry.anchors.isEmpty || !uniqueStrings entry.anchors then
      throw s!"deferred selector entity {entry.entityIndex} has no anchors or repeats an anchor"

  let mut entities := initial
  let mut pending := deferred
  let mut results := Resolution.settle entities
  let mut failures : Array (Nat × String) := #[]
  for _ in [0:deferred.size + 1] do
    let mut ready : Array (Entry × List (String × String)) := #[]
    for entry in pending do
      let mut bindings := []
      let mut complete := true
      for anchor in entry.anchors do
        match resolveAnchor entry.entityIndex anchor results with
        | some binding => bindings := bindings ++ [(anchor, binding)]
        | none => complete := false
      if complete then ready := ready.push (entry, bindings)
    if ready.isEmpty then break
    for (entry, bindings) in ready do
      pending := pending.filter (·.entityIndex != entry.entityIndex)
      match replay entry.entityIndex bindings with
      | .ok rows =>
        let entity := entities[entry.entityIndex]!
        entities := entities.set! entry.entityIndex { entity with rows }
      | .error why =>
        failures := failures.push (entry.entityIndex, why)
    results := Resolution.settle entities

  for entry in pending do
    failures := failures.push (entry.entityIndex,
      s!"AST_CONTAINS_BINDING anchors {reprStr entry.anchors} did not settle")
  results := Resolution.settle entities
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
