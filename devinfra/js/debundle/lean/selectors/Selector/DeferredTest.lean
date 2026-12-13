module

import Selector.Deferred

public section

open Selector.Deferred
open Selector.Resolution

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def oneRow (unit : Selector.Source.SourceUnitOrdinal) (binding : String) : Row :=
  { places := #[{ unit, binding := some binding }] }

def main : IO Unit := do
  let placeholders : Array Entity := #[
    { exports := #["A"], rows := #[] },
    { exports := #["B"], rows := #[] },
  ]
  let deferred : Array Entry := #[
    { entityIndex := 0, anchors := #["Pinned"] },
    { entityIndex := 1, anchors := #["A"] },
  ]
  let resolveAnchor : Nat → String → Array Result → Option String := fun _ anchor results =>
    if anchor == "Pinned" then some "pinned-binding"
    else if anchor == "A" then settledBinding results 0 0
    else none
  let replay : Nat → List (String × String) → Except String (Array Row) := fun entityIndex bindings =>
    if entityIndex == 0 && bindings == [("Pinned", "pinned-binding")] then
      .ok #[oneRow 10 "source-a"]
    else if entityIndex == 1 && bindings == [("A", "source-a")] then
      .ok #[oneRow 11 "source-b"]
    else .error "replay received unexpected bindings"
  let settled ← IO.ofExcept (Selector.Deferred.settle placeholders deferred resolveAnchor replay)
  check (settledBinding settled 0 0 == some "source-a")
    "first deferred entity did not settle from its fixed pin anchor"
  check (settledBinding settled 1 0 == some "source-b")
    "second deferred entity did not replay after the first entity settled"

  let ambiguous : Array Entity := #[
    { exports := #["A"], rows := #[oneRow 1 "left", oneRow 2 "right"] },
    { exports := #["B"], rows := #[] },
  ]
  let waiting : Array Entry := #[{ entityIndex := 1, anchors := #["A"] }]
  let anchorFromA : Nat → String → Array Result → Option String := fun _ _ results =>
    settledBinding results 0 0
  let mustNotRun : Nat → List (String × String) → Except String (Array Row) := fun _ _ =>
    .ok #[oneRow 3 "incorrect-first-row"]
  let unresolved ← IO.ofExcept (Selector.Deferred.settle ambiguous waiting anchorFromA mustNotRun)
  check (settledBinding unresolved 0 0 == none)
    "settledBinding selected an arbitrary first row for an ambiguous anchor"
  match unresolved[1]? with
  | some (Except.error (Rejection.invalid reason)) =>
    check (reason.contains "did not settle") "unsettled anchor error lost its cause"
  | _ => throw (IO.userError "unsettled deferred entity was not rejected")

  match Selector.Deferred.settle placeholders #[{ entityIndex := 0, anchors := #[] }] resolveAnchor replay with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted deferred entry with no anchors")

end
