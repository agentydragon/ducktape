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
    { columns := #[.named "A"], rows := #[] },
    { columns := #[.named "B"], rows := #[] },
  ]
  let deferred : Array Entry := #[
    { entityIndex := 0, anchors := #["Pinned"] },
    { entityIndex := 1, anchors := #["A"] },
  ]
  let resolveAnchor : Nat → String → Referent := fun _ anchor =>
    if anchor == "Pinned" then .fixed "pinned-binding"
    else if anchor == "A" then .projected 0 0
    else .unprojected
  let replay : Nat → List (String × String) → Except String (Array Row) := fun entityIndex bindings =>
    if entityIndex == 0 && bindings == [("Pinned", "pinned-binding")] then
      .ok #[oneRow 10 "source-a"]
    else if entityIndex == 1 && bindings == [("A", "source-a")] then
      .ok #[oneRow 11 "source-b"]
    else .error "replay received unexpected bindings"
  -- Non-contiguous dependents of a replay must see the fresh binding.
  -- The middle entity has no dependency and a separate invalid reference.
  let reader : Entity := {
    columns := #[.named "C"]
    references := #[⟨"via", .projected 2 0⟩]
    rows := #[{ oneRow 12 "c" with free := [("via", "a")] },
      { oneRow 13 "d" with free := [("via", "b")] }] }
  let disjoint := { reader with references := #[⟨"via", .projected 10 0⟩] }
  let (updated, changed) ← IO.ofExcept (Selector.Deferred.settleWithEntities
    #[reader, disjoint, placeholders[0]!] #[⟨2, #["Pinned"]⟩] resolveAnchor
    (fun _ _ => .ok #[oneRow 10 "b"]))
  check (Selector.Resolution.settled changed 0 0 == some "d") "stale projected dependent"
  check (changed.toList.zip (Selector.Resolution.settle updated).toList |>.all
    fun (a,b) => sameResult a b) "incremental replay differs from a full solve"

  -- A subscriber of the reader must wake even though the replay
  -- changed the reader only indirectly via its projected reference.
  let indirect ← IO.ofExcept (Selector.Deferred.settle #[reader, placeholders[1]!, placeholders[0]!]
    #[⟨1, #["A"]⟩, ⟨2, #["Pinned"]⟩] resolveAnchor fun i bindings =>
      if i == 2 then .ok #[oneRow 10 "a"]
      else if bindings == [("A", "c")] then .ok #[oneRow 11 "woken"]
      else .error "wrong narrowed anchor")
  check (Selector.Resolution.settled indirect 1 0 == some "woken") "missed indirect wakeup"

  let count := 1024
  let chain := (Array.range count).map fun i => ({ entityIndex := i, anchors := #["prev"] } : Entry)
  let (filled, final) ← IO.ofExcept (Selector.Deferred.settleWithEntities
    (Array.replicate count placeholders[0]!) chain
    (fun i _ => if i == 0 then .fixed "0" else .projected (i-1) 0)
    fun i bs => if bs == [("prev", toString i)] then .ok #[oneRow 1 (toString (i+1))]
      else .error "wrong chain input")
  check (Selector.Resolution.settled final (count-1) 0 == some (toString count)) "chain did not finish"
  for (a,b) in final.zip (Selector.Resolution.settle filled) do
    check (reprStr a == reprStr b) "chain differs from full resolution"

  let settled ← IO.ofExcept (Selector.Deferred.settle placeholders deferred resolveAnchor replay)
  check (Selector.Resolution.settled settled 0 0 == some "source-a")
    "first deferred entity did not settle from its fixed pin anchor"
  check (Selector.Resolution.settled settled 1 0 == some "source-b")
    "second deferred entity did not replay after the first entity settled"

  let ambiguous : Array Entity := #[
    { columns := #[.named "A"], rows := #[oneRow 1 "left", oneRow 2 "right"] },
    { columns := #[.named "B"], rows := #[] },
  ]
  let waiting : Array Entry := #[{ entityIndex := 1, anchors := #["A"] }]
  let anchorFromA : Nat → String → Referent := fun _ _ => .projected 0 0
  let mustNotRun : Nat → List (String × String) → Except String (Array Row) := fun _ _ =>
    .ok #[oneRow 3 "incorrect-first-row"]
  let unresolved ← IO.ofExcept (Selector.Deferred.settle ambiguous waiting anchorFromA mustNotRun)
  check (Selector.Resolution.settled unresolved 0 0 == none)
    "Selector.Resolution.settled selected an arbitrary first row for an ambiguous anchor"
  match unresolved[1]? with
  | some (Except.error (Rejection.invalid reason)) =>
    check (reason.contains "did not settle") "unsettled anchor error lost its cause"
  | _ => throw (IO.userError "unsettled deferred entity was not rejected")

  -- Ready entries on both sides of a waiting one must replay together.
  -- A failure in the same wave does not lose the delayed dependency.
  let mixed := deferred.push ⟨2, #["Pinned"]⟩
  let results ← IO.ofExcept (Selector.Deferred.settle (placeholders.push placeholders[0]!) mixed
    resolveAnchor fun i bindings => if i == 2 then .error "bad replay" else replay i bindings)
  check (Selector.Resolution.settled results 1 0 == some "source-b") "lost a waiting selector"
  match results[2]? with
  | some (.error (.invalid "bad replay")) => pure ()
  | _ => throw (IO.userError "lost a failed replay")

  check (!(Selector.Deferred.settle placeholders (deferred.push deferred[0]!) resolveAnchor replay).isOk)
    "accepted two replays for one entity"
  check (!(Selector.Deferred.settle placeholders #[⟨0, #["Pinned", "Pinned"]⟩] resolveAnchor replay).isOk)
    "accepted a repeated anchor"

  match Selector.Deferred.settle placeholders #[{ entityIndex := 0, anchors := #[] }] resolveAnchor replay with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted deferred entry with no anchors")

end
