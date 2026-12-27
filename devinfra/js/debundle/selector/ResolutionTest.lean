module

import Selector.Globals
import Selector.Resolution

public section

open Selector.Resolution

private def row (unit : Selector.Source.SourceUnitOrdinal) (binding : String) (free : List (String × String) := []) : Row :=
  { places := #[{ unit, binding := some binding }], free }

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

def main : IO Unit := do
  let exported : Array Export := #[
    { name := "X", module := "a", referent := .fixed "a" },
    { name := "X", module := "b", referent := .fixed "b" }]
  check (classify "X" "a" exported #[] #[] == .reference exported[0]!) "local export did not win"
  check (classify "X" "c" exported #[] #[] == .ambiguous #["a", "b"]) "ambiguous export accepted"
  check (classify "console" "c" exported Selector.Globals.names #[] == .global) "global not recognized"
  check (classify "console" "c" exported Selector.Globals.names #["console"] == .wildcard) "shadowing ignored"
  let exportIndex := ExportIndex.of exported
  let globals := Std.HashSet.ofList Selector.Globals.names.toList
  let shadowed := ({} : Std.HashSet String).insert "console"
  for name in #["X", "console", "missing"] do
    for module in #["a", "b", "c"] do
      let old := classify name module exported Selector.Globals.names #["console"]
      let indexed := classifyIndexed name module exportIndex globals shadowed
      check (indexed == old) s!"indexed classification changed {module}::{name}"
  let base : Entity := { columns := #[.named "Anchor"], rows := #[row 0 "a"] }
  let dependent : Entity := {
    columns := #[.named "Reader"]
    rows := #[row 1 "b" [("Anchor", "a")], row 2 "c" [("Anchor", "z")]]
    references := #[{ name := "Anchor", referent := .projected 0 0 }]
  }
  let transitive : Entity := {
    columns := #[.named "Last"]
    rows := #[row 3 "d" [("Reader", "b")], row 4 "e" [("Reader", "c")]]
    references := #[{ name := "Reader", referent := .projected 1 0 }]
  }
  let entities := #[base, dependent, transitive]
  let settled := settle entities
  check (decisions dependent settled[1]! == #[.resolved { unit := 1, binding := some "b" } true])
    "reference did not narrow dependent"
  check (decisions transitive settled[2]! == #[.resolved { unit := 3, binding := some "d" } true])
    "reference fixpoint did not narrow transitive dependent"
  let openAnchor := { base with rows := #[row 0 "a", row 5 "z"] }
  let openResults := settle #[openAnchor, dependent]
  check (decisions dependent openResults[1]! == #[.ambiguous #[{ unit := 1, binding := some "b" },
    { unit := 2, binding := some "c" }]]) "unsettled anchor narrowed a reference"
  let conflict := { dependent with rows := #[row 1 "b" [("Anchor", "z")]] }
  match (settle #[base, conflict])[1]! with
  | .error (.conflict names) => check (names == #["Anchor"]) "wrong conflict witness"
  | _ => throw (IO.userError "inconsistent reference did not conflict")
  let conflictEntities := #[base, conflict]
  let conflictResults := settle conflictEntities
  let explanation := propagationExplanation conflictEntities conflictResults 1
  check (explanation == #[{
    entity := 1, reference := "Anchor", targetEntity := 0, binding := "a", eliminatedRows := 1
  }]) "reference propagation did not explain the eliminated candidate"
  check (propagationExplanationWithStable conflictEntities conflictResults
      (stableBindings conflictEntities conflictResults) 1 == explanation)
    "shared stable bindings changed the propagation explanation"
  let mut chainEntities : Array Entity := #[{
    columns := #[.named "E0"]
    rows := #[row 0 "v0"]
  }]
  for index in [1:10] do
    let previous := index - 1
    let previousName := s!"E{previous}"
    let previousBinding := s!"v{previous}"
    chainEntities := chainEntities.push {
      columns := #[.named s!"E{index}"]
      rows := #[
        row ⟨index * 2⟩ s!"v{index}" [(previousName, previousBinding)],
        row ⟨index * 2 + 1⟩ s!"other{index}" [(previousName, "other")]
      ]
      references := #[{ name := previousName, referent := .projected previous 0 }]
    }
  chainEntities := chainEntities.push {
    columns := #[.named "Last"]
    rows := #[row 30 "last" [("E9", "other")]]
    references := #[{ name := "E9", referent := .projected 9 0 }]
  }
  let chainResults := settle chainEntities
  let bounded := propagationExplanation chainEntities chainResults 10
  check (bounded.size == 8) "propagation explanation exceeded or missed its eight-step cap"
  let pin := { base with distinct := false }
  let other := { base with columns := #[.named "Other"] }
  let same := #[base, other, pin, other]
  let table ← IO.ofExcept (decide same (settle same))
  let found := table.conflicts
  check (found.size == 3 && found[0]? == some ⟨0, 1⟩ && found[1]? == some ⟨0, 0⟩ &&
    found[3]? == some ⟨0, 0⟩) "collision lost the first claimant, changed its peer or included a pin"
  let disjoint := #[base, pin, { other with rows := #[row 1 "b"] }]
  let clear ← IO.ofExcept (decide disjoint (settle disjoint))
  check clear.conflicts.isEmpty "distinct units or a pin caused a collision"
  let global := { base with globals := #["console"], rows := #[row 0 "a" [("console", "other")]] }
  match narrow global with
  | .error .noMatch => pure ()
  | _ => throw (IO.userError "global spelling was not enforced")
  let broad := { base with rows := (List.range 101).toArray.map (fun n => row ⟨n⟩ s!"v{n}") }
  match narrow broad with
  | .error (.tooBroad 101) => pure ()
  | _ => throw (IO.userError "candidate cap was not enforced")
  let group : Entity := {
    columns := #[.named "First", .named "Second"]
    rows := #[
      { places := #[{ unit := 0, binding := some "a" }, { unit := 1, binding := some "b" }] },
      { places := #[{ unit := 0, binding := some "a" }, { unit := 2, binding := some "c" }] }]
    references := #[{ name := "Unprojected", referent := .unprojected }]
  }
  let grouped := decisions group (narrow group)
  check (grouped[0]? == some (.resolved { unit := 0, binding := some "a" } false))
    "partly ambiguous group incorrectly credited references"
  let duplicates := { base with rows := (List.range 101).toArray.map (fun _ => row 0 "a") }
  match narrow duplicates with
  | .ok _ => pure ()
  | _ => throw (IO.userError "identical places counted as too broad")
  let invalid := { dependent with references := #[{ name := "Anchor", referent := .projected 9 0 }] }
  match (settle #[invalid])[0]! with
  | .error (.invalid _) => pure ()
  | _ => throw (IO.userError "out-of-range reference was not rejected")
  let claim : Entity := {
    columns := #[.anonymous "main" "owner" 0 0]
    rows := #[{ places := #[{ unit := 0 }] }]
  }
  match (settle #[claim, dependent])[1]! with
  | .error (.invalid _) => pure ()
  | _ => throw (IO.userError "a reference to an anonymous statement was not rejected")

end
