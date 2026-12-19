module

import Operations.CallablePromotion
import Operations.InputSlices
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles
open EsmSplit.Approaches.Operations.CallablePromotion

private def entry := "entry.mjs"
private def target := "parts/make.mjs"
private def used := "function make() { return 7; }"
private def nested := "function () { /* 🌱 */ return 8; }"
private def unused := "function spare() { return " ++ nested ++ "; }"

private def source (other : String) :=
  "export {}; " ++ used ++ "\n" ++ other ++ "\nexport const answer = make(); export const alias = spare;"

private def fixture (other : String) (rename := false) : Except String CallableReceiver.Plan :=
  let ops : List Operation := [.move ⟨entry, target, [1], .exact []⟩]
  let ops := if rename then ops ++ [.rename ⟨target, "make", "build"⟩] else ops
  CallableReceiver.prepare [(entry, source other)] entry ops

private inductive Outcome where
  | publish
  | incomplete
  | invalid
  | countLimit
  | byteLimit
  deriving BEq

private def probe (texts : List String) : IO CallableSource.Lookup := do
  let ⟨budget⟩ ← IO.ofExcept (preflight texts 10 1)
  let some lookup := cache? texts budget | throw (IO.userError "reparse failed")
  return lookup

private def cacheChecks (plan : CallableReceiver.Plan) (tree : Readback) : IO Unit := do
  let some file := tree.files.get? target | throw (IO.userError "missing target")
  let some moved := file.sourceText | throw (IO.userError "missing staged text")
  let original := source unused
  let lookup ← probe (parserInputs plan tree)
  unless (lookup moved).isSome && (lookup original).isSome &&
      (lookup (original.replace "🌱" "🌲")).isNone do
    throw (IO.userError "cache key must include exact source bytes")
  let locate := fun cache readback =>
    CallableSource.cachedLocations? cache plan.input plan.initial plan.final readback 1
  let missing ← probe [original]
  unless (locate lookup tree).isSome && (locate missing tree).isNone do
    throw (IO.userError "missing physical parse must fail without fallback")
  -- Both texts are cached, but these physical nodes belong to a different file.
  let crossed := { tree with files := tree.files.insert target { file with sourceText := some original } }
  if (locate lookup crossed).isSome then throw (IO.userError "crossed nodes and text")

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
    if label == "unchanged" then cacheChecks plan tree
    -- A partial list can pass per-entry checks, but never the view check.
    -- Conversely, do not let a view mismatch mask a bad per-entry validator.
    let supplied := check plan tree entries
    unless supplied.isOk == (outcome == .publish || outcome == .incomplete) do
      throw (IO.userError s!"{label}: unexpected per-entry result")
    if label == "edited" then
      let _ ← IO.ofExcept (check plan tree [((1, 1), used)])
    let result := (InputSlices.checkRequired plan tree entries).map fun _ => ()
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
  let inputs := List.replicate 4 text
  unless (preflight inputs 16384 128).isOk && !(preflight (inputs ++ ["x"]) 1 1).isOk &&
      !(preflight inputs 16385 1).isOk && !(preflight inputs 1 129).isOk do
    throw (IO.userError "wrong parser byte, unit or traversal limit")
  let files := List.replicate 256 "export {};"
  unless (preflight files 1 1).isOk && !(preflight ("x" :: files) 1 1).isOk do
    throw (IO.userError "wrong parser input count limit")
  unless (bounds [((1, 1), text)]).isOk && !(bounds [((1, 1), text ++ "a")]).isOk do
    throw (IO.userError "wrong UTF-8 byte limit")
  stage root "count" original original (batch (maxEntries + 1)) .countLimit
  stage root "fabricated" original original (batch 217) .invalid
  stage root "bytes" original original [((1, 1), text ++ "a")] .byteLimit
  let inner := "function () { /*" ++ String.ofList (List.replicate (maxBytes / 8) '🌱') ++ "*/ }"
  let outer := "function make() { return " ++ inner ++ "; }"
  unless (bounds [((1, 1), outer)]).isOk && !(bounds [((1, 1), outer), ((1, 2), inner)]).isOk do
    throw (IO.userError "nested text must be charged again")

/-- One moved declaration plus 108 factory/inner pairs. Construct the
expected table from the program fragments, independently of projection. -/
private def largeView (root : System.FilePath) : IO Unit := do
  let factories := (List.range 107).map fun i =>
    let inner := "function () { return " ++ toString i ++ "; }"
    ("function factory" ++ toString i ++ "() { return " ++ inner ++ "; }", inner)
  let pairs := factories ++ [(unused, nested)]
  let body := String.intercalate "\n" (pairs.map Prod.fst)
  let plan ← IO.ofExcept (fixture body)
  let rows : Entries := ((1, 1), used) :: pairs.zipIdx.flatMap fun ((outer, inner), i) =>
    [((i + 2, 1), outer), ((i + 2, 2), inner)]
  unless rows.length == 217 && InputSlices.required plan plan.final.startupDisplay == some rows do
    throw (IO.userError "expected all 217 original ordinary sites")
  stage root "large" plan plan rows .publish
  let firstRows := rows.dropLast
  stage root "large-firstRows" plan plan firstRows .incomplete
  stage root "large-text" plan plan (firstRows ++ [((109, 2), nested.replace "🌱" "🌲")]) .invalid
  stage root "large-key" plan plan (firstRows ++ [((109, 3), nested)]) .invalid

public def main : IO Unit := IO.FS.withTempDir fun root => do
  let original ← IO.ofExcept (fixture unused)
  limits root original
  largeView root
  let some full := InputSlices.required original original.final.startupDisplay
    | throw (IO.userError "missing original projection")
  -- An alias does not create a site. The uncalled nested site is still required.
  unless full == [((1, 1), used), ((2, 1), unused), ((2, 2), nested)] do
    throw (IO.userError "unexpected original projection")
  stage root "unchanged" original original full .publish
  let edited ← IO.ofExcept (fixture (unused.replace "🌱" "🌲"))
  stage root "edited" edited original full .invalid
  stage root "omitted" original original [((1, 1), used), ((2, 1), unused)] .incomplete
  stage root "empty" original original [] .incomplete
  let renamed ← IO.ofExcept (fixture unused true)
  let some current := InputSlices.required renamed renamed.final.startupDisplay
    | throw (IO.userError "missing renamed projection")
  unless current == full.drop 1 && (InputSlices.required renamed []).isNone do
    throw (IO.userError "stale display or lost untouched sites")
  stage root "renamed" renamed renamed current .publish
  stage root "stale" renamed renamed full .invalid
  -- The smaller view is individually valid on the original tree too.
  stage root "wrong-plan" original original current .incomplete
  let absent ← IO.ofExcept (CallableReceiver.prepare
    [(entry, "const seed = 7; export const answer = seed;")] entry
    [.move ⟨entry, target, [0], .exact []⟩])
  stage root "absent" absent absent [] .incomplete
  stage root "missing" original original [((1, 1), used), ((2, 3), nested)] .invalid
  stage root "zero" original original [((1, 0), used)] .invalid
  stage root "duplicate" original original (full ++ full) .invalid
  stage root "altered" original original [((1, 1), used), ((2, 1), unused),
    ((2, 2), nested.replace "🌱" "🌲")] .invalid
  stage root "swapped" original original [((1, 1), unused), ((2, 1), used)] .invalid
