module

import Operations.CallablePromotion
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles
open EsmSplit.Approaches.Operations.CallablePromotion

private def entry := "entry.mjs"
private def target := "parts/make.mjs"
private def used := "function make() { return 7; }"
private def nested := "function () { /* 🌱 */ return 8; }"
private def unused := "function spare() { return " ++ nested ++ "; }"
private def full : Entries := [((1, 1), used), ((2, 1), unused), ((2, 2), nested)]

private def source (other : String) :=
  "export {}; " ++ used ++ "\n" ++ other ++ "\nexport const answer = make();"

private def fixture (other : String) (rename := false) : Except String CallableReceiver.Plan :=
  let ops : List Operation := [.move ⟨entry, target, [1], .exact []⟩]
  let ops := if rename then ops ++ [.rename ⟨target, "make", "build"⟩] else ops
  CallableReceiver.prepare [(entry, source other)] entry ops

/-- A fixed fixture expectation independent of the list under test. The full
connector must instead use its authenticated view derivation. -/
private def fixtureView : Derive := fun plan display =>
  if plan.entry == entry && plan.sources == [(entry, source unused)] && display.isEmpty then
    some full
  else none

private inductive Outcome where
  | publish
  | incomplete
  | invalid
  | countLimit
  | byteLimit
  deriving BEq

private def stage (root : System.FilePath) (label : String) (author plan : CallableReceiver.Plan)
    (entries : Entries) (outcome : Outcome) : IO Unit := do
  let parts ← author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let out := root / label
  let verdict ← certifyOutput parts out (root / "work") fun tree => do
    if ← out.pathExists then throw (IO.userError s!"{label}: published before check")
    -- All negatives reach source checking with a valid physical replay.
    let _ ← IO.ofExcept (GraphRealization.check plan.input plan.initial plan.final tree)
    -- A partial list can pass per-entry checks, but never the view check.
    -- Conversely, do not let a view mismatch mask a bad per-entry validator.
    let supplied := check plan tree entries
    unless supplied.isOk == (outcome == .publish || outcome == .incomplete) do
      throw (IO.userError s!"{label}: unexpected per-entry result")
    if label == "edited" then
      let _ ← IO.ofExcept (check plan tree [((1, 1), used)])
    let result := (checkView fixtureView plan tree entries).map fun _ => ()
    match outcome, result with
    | .countLimit, .error "callable source count limit exceeded"
    | .byteLimit, .error "callable source byte limit exceeded"
    | .incomplete, .error "callable source view is missing or different"
    | .invalid, .error _ | .publish, .ok () => return result
    | _, _ => throw (IO.userError s!"{label}: wrong gate result {repr result}")
  let accept := outcome == .publish
  unless verdict.isOk == accept && (← out.pathExists) == accept do
    throw (IO.userError s!"{label}: unexpected publication result {repr verdict}")
  if accept then
    unless ← (out / target).pathExists do throw (IO.userError "missing moved file")

private def batch (n : Nat) : Entries := (List.range n).map fun unit => ((unit, 1), used)

private def limits (root : System.FilePath) (original : CallableReceiver.Plan) : IO Unit := do
  unless (bounds (batch maxEntries)).isOk && !(bounds (batch (maxEntries + 1))).isOk do
    throw (IO.userError "wrong count limit")
  let text := String.ofList (List.replicate (maxBytes / 4) '🌱')
  unless (bounds [((1, 1), text)]).isOk && !(bounds [((1, 1), text ++ "a")]).isOk do
    throw (IO.userError "wrong UTF-8 byte limit")
  stage root "count" original original (batch 217) .countLimit
  stage root "bytes" original original [((1, 1), text ++ "a")] .byteLimit
  let inner := "function () { /*" ++ String.ofList (List.replicate (maxBytes / 8) '🌱') ++ "*/ }"
  let outer := "function make() { return " ++ inner ++ "; }"
  unless (bounds [((1, 1), outer)]).isOk && !(bounds [((1, 1), outer), ((1, 2), inner)]).isOk do
    throw (IO.userError "nested text must be charged again")

public def main : IO Unit := IO.FS.withTempDir fun root => do
  let original ← IO.ofExcept (fixture unused)
  limits root original
  -- A separate submission; the gate derives the required rows from
  -- the fixture plan, including the uncalled nested function.
  stage root "unchanged" original original [((1, 1), used), ((2, 1), unused), ((2, 2), nested)] .publish
  let edited ← IO.ofExcept (fixture (unused.replace "🌱" "🌲"))
  stage root "edited" edited original full .invalid
  stage root "omitted" original original [((1, 1), used), ((2, 1), unused)] .incomplete
  stage root "empty" original original [] .incomplete
  let renamed ← IO.ofExcept (fixture unused true)
  stage root "renamed" renamed renamed full .invalid
  stage root "missing" original original [((1, 1), used), ((2, 3), nested)] .invalid
  stage root "zero" original original [((1, 0), used)] .invalid
  stage root "duplicate" original original (full ++ full) .invalid
  stage root "altered" original original [((1, 1), used), ((2, 1), unused),
    ((2, 2), nested.replace "🌱" "🌲")] .invalid
  stage root "swapped" original original [((1, 1), unused), ((2, 1), used)] .invalid
