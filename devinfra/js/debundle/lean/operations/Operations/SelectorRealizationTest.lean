module

import Operations.SelectorRealization
import Operations.SlicePlacement
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import NativeJs.Input

open EsmSplit EsmSplit.Approaches.Operations
open Resolved SelectorReadback SelectorRealization ModuleFiles

private def entry := "entry.mjs"

private def pin (path binding readable : String) : SelectorCandidates.ModuleSpec :=
  { path, spec := { imports := some #[], members := #[{ name := some readable, binding := { name := binding } }] } }

/-- Exercise the printer and independent parser before deciding publication. -/
private def stage (root : System.FilePath) (label : String) (author : GraphState)
    (verify : Readback → IO (Except String Unit)) : IO (Except String Unit) := do
  let parts ← author.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  certifyOutput parts (root / label) (root / "work") verify

/-- Invoke the production callback with a successful logical-program
comparison. The physical checker must still validate the staged files. -/
private def gate {ps input initial existing mode}
    (initialized : GraphState.init ps entry input = .ok initial)
    (route : NamedSlices.Routed input) (attempts : List Move)
    (run : Selection initial existing mode) (failed : SelectorCoverage.Refusals run)
    (plan : Plan run facts true) (tree : Readback) : Except String Unit := do
  let chosen := route.checked
  let ⟨covered⟩ ← SelectorCoverage.check [chosen] [] attempts run failed
  let ⟨agree⟩ ← SelectorReadback.check [chosen.chunk] run.moves
    (operations mode run.steps.toList) plan.names.state
  if kept : SelectorResolution.retained [chosen] run.moves = true then
    let ⟨proof⟩ ← SelectorRealization.stage initialized plan covered agree kept tree _ rfl
      (fun _ => GraphRealization.check input initial plan.names.state tree)
    let ⟨delivered⟩ ← NamedSlices.deliver [route] proof
    have _installed := delivered.staged.installed
    return ()
  throw "wrong selector"

private def sharedDeclaration (root : System.FilePath) : IO Unit := do
  let source := "const {x:a, y:b} = {x:1, y:2}; export const result = a + b;"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)
  let a := pin "pair" "a" "first"
  let b := pin "pair" "b" "second"
  let both := { a with spec := { a.spec with members := a.spec.members ++ b.spec.members } }
  let resolve := fun spec => IO.ofExcept ((SelectorOutput.resolveChunkWithDiagnostics
    { chunk := "main", program := parsed.program, modules := #[spec], importOrder := #["pair"],
      chunkImports := some #[.module "pair"],
      sourceSha256 := some digest }).mapError (·.reason))
  let (single, receipt) ← resolve a
  let (placement, bothReceipt) ← resolve both
  let chunk : ChunkPlacement := { chunk := "main", file := entry, placement }
  let chosen ← IO.ofExcept (SelectorResolution.certify input #[both] chunk bothReceipt)
  let checkSingle := fun candidate =>
    SelectorResolution.certify input #[a] { chunk with placement := candidate } receipt
  let _ ← IO.ofExcept (checkSingle single)
  -- The same ordinal and owner are valid for a alone. The second readable
  -- name must not travel with the unit unless requested too.
  let repeated := { single with members := single.members.map fun names => names ++ names }
  for extra in [placement, repeated] do
    let .error why := checkSingle extra | throw (IO.userError "accepted an extra alias on a claimed unit")
    unless why.contains "resolved members" do throw (IO.userError why)
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [] [])
  match initialized : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    let (run, _) ← IO.ofExcept ((execute initial [] false steps).mapError (·.refusal.reason))
    let plan ← IO.ofExcept ((planEdits run facts true false).mapError (·.2.reason))
    let staged := gate initialized (.plain chosen) (steps.flatMap (·.moves)) run (SelectorCoverage.noneRefused run) plan
    IO.ofExcept (← stage root "pair" plan.names.state (fun tree => pure (staged tree)))
    let printed ← IO.FS.readFile (root / "pair" / "main/pair.mjs")
    unless printed.contains "first" && printed.contains "second" do
      throw (IO.userError "missing authorized aliases on the same unit")

private def splitGate : IO Unit := do
  let source := "function h(x){return x+1} const earlier=3; export const mid=40; export function read(){return h(mid)} const spare=2;"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let a := pin "api" "read" "read"
  let owner := { a with spec := { a.spec with privateHelpers := true } }
  let spec : SelectorCandidates.ChunkProgram :=
    { chunk := "main", program := parsed.program, modules := #[owner, pin "other" "mid" "mid"],
      importOrder := #["other","api","rest"], mode := .catchallIntervals "rest",
      sourceSha256 := some (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)) }
  let origin ← IO.ofExcept (SelectorResolution.certifyWithOrigins input entry spec)
  let old := origin.checked
  let child := "api-part-0"
  let projected ← IO.ofExcept (NamedSlices.project origin ["api"])
  let chunk := projected.checked.chunk
  let some routes := projected.slices | throw (IO.userError "missing slices")
  if (NamedSlices.projectSlices origin ["api"] (routes.filter (·.physicalOwner != child))).isOk then
    throw (IO.userError "lost an inferred route after proposal")
  let logical := fun (key : String) => (routes.find? (·.physicalOwner == key)).map (·.logicalOwner)
  unless logical child == some "api" && logical "rest-part-4" == some "rest" do
    throw (IO.userError "incorrect logical route")
  if (SelectorResolution.certify input old.modules chunk old.receipt).isOk then
    throw (IO.userError "accepted unmoved helper pin")
  if (Resolved.steps input [chunk] [] []).isOk then
    throw (IO.userError "projected helper routes without explicit requests entered publication")

private def suite (root : System.FilePath) : IO Unit := do
  splitGate
  sharedDeclaration root
  let source := "const a = 7; const b = 7; function tag(strings) { return 1; } export const result = a + b + tag`x`;"
  let modules := #[pin "left" "a" "first", pin "right" "b" "second"]
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)
  let (placement, receipt) ← IO.ofExcept ((SelectorOutput.resolveChunkWithDiagnostics
    { chunk := "main", program := parsed.program, modules, importOrder := modules.map (·.path),
      chunkImports := some #[.module "left", .module "right"],
      sourceSha256 := some digest }).mapError (·.reason))
  let chunk : ChunkPlacement := { chunk := "main", file := entry, placement }
  let chosen ← IO.ofExcept (SelectorResolution.certify input modules chunk receipt)
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [] [])
  let attempts := steps.flatMap (·.moves)
  match initialized : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    let (run, _) ← IO.ofExcept ((execute initial [] false steps).mapError (·.refusal.reason))
    let edits ← IO.ofExcept ((edit run).mapError (·.reason))
    let plan ← IO.ofExcept ((planEdits run facts true false).mapError (·.2.reason))
    let staged := gate initialized (.plain chosen) attempts run (SelectorCoverage.noneRefused run) plan
    let strict := SelectorRealization.check initialized [chosen] [] attempts run
      (SelectorCoverage.noneRefused run) edits
    IO.ofExcept (← stage root "all" edits.state fun tree => do
      let ⟨proof⟩ ← IO.ofExcept (strict tree)
      let _ ← IO.ofExcept (checkRequests [chunk] [] tree)
      -- The two equal constants commute. Only the exact request order
      -- distinguishes these layouts, including extra bare edges.
      for row in ( [[.module "right", .module "left"], [.module "left"],
          [.module "left", .module "right", .module "extra"]] : List (List Resolved.ImportEntry)) do
        let changed := { chunk with placement := { placement with chunkImports := some row } }
        if (checkRequests [changed] [] tree).isOk then
          throw (IO.userError "accepted a different authored entry row")
      let redirect ← IO.ofExcept (NativeJs.resolveSource "import './right.mjs'; export const first = 7;")
      let changed := {tree with files := tree.files.insert "main/left.mjs" redirect.program}
      if (checkRequests [chunk] [] changed).isOk then
        throw (IO.userError "accepted a bare request in an explicitly empty owner")
      IO.ofExcept (staged tree)
      have _once := proof.once
      -- The old name restores to the same identity as its alias. Reject the
      -- stale spelling on the physical side, before trusting restoration.
      let path := "main/left.mjs"
      let printed ← IO.FS.readFile (tree.directory / path)
      unless printed.contains "first" do throw (IO.userError "missing physical alias")
      let stale ← IO.ofExcept (NativeJs.resolveSource (printed.replace "first" "a"))
      let tampered := { tree with files := tree.files.insert path stale.program }
      if (staged tampered).isOk then throw (IO.userError "accepted stale physical spelling")
      let changed ← IO.ofExcept (NativeJs.resolveSource (printed.replace "7" "8"))
      if (staged { tree with files := tree.files.insert path changed.program }).isOk then
        throw (IO.userError "accepted a changed physical body")
      let raw ← IO.ofExcept (GraphRealization.decode input edits.state tree)
      let installed ← IO.ofExcept (CoreJS.LinkedInput.installTemplates raw edits.state.templates)
      unless installed.modules.length == raw.modules.length + 1 do
        throw (IO.userError "expected live template provider")
      return .ok ())
    -- A different alias accepted by the ordinary rename checker and printed
    -- correctly for its own graph is still wrong for the authored selector.
    let [a, b] := renames run.moves | throw (IO.userError "expected two aliases")
    let mislabeled ← IO.ofExcept (([{ a with owner := b.owner }, b].foldlM Names.push
      (unchanged run.state facts (renameClaims (renames run.moves)))).mapError (·.reason))
    let stale ← stage root "label" mislabeled.state fun tree => do
      IO.ofExcept (staged tree)
      pure ((SelectorRealization.check initialized [chosen] [] attempts run
        (SelectorCoverage.noneRefused run) mislabeled tree).map fun _ => ())
    unless (stale matches .error "unexpected rename log") && !(← (root / "label").pathExists) do
      throw (IO.userError "accepted stale owner label with unchanged operation")
    let changed := { a with operation := { a.operation with to := "other" } }
    let wrong ← IO.ofExcept (([changed, b].foldlM Names.push
      (unchanged run.state facts (renameClaims (renames run.moves)))).mapError (·.reason))
    let bad ← stage root "changed" wrong.state fun tree => do
      let _ ← IO.ofExcept (GraphRealization.check input initial wrong.state tree)
      if (strict tree).isOk then throw (IO.userError "changed physical alias passed")
      pure ((SelectorRealization.check initialized [chosen] [] attempts run
        (SelectorCoverage.noneRefused run) wrong tree).map fun _ => ())
    unless (bad matches .error "unexpected rename log") && !(← (root / "changed").pathExists) do
      throw (IO.userError "accepted a different alias plan")
    -- Check a refusal and a disjoint survivor against a separately declared subset.
    let retry := { chunk with placement := { placement with
      imports := [("left", [.module "missing"]), ("right", [])]
      chunkImports := some [.module "right"] } }
    let chosen ← IO.ofExcept (SelectorResolution.certify input modules retry receipt)
    let [request] ← IO.ofExcept (Resolved.steps input [retry] [] []) | throw (IO.userError "expected one chunk")
    let attempts := request.moves
    let first := { request with moves := attempts.take 1 }
    let start := empty initial []
    let [remaining] ← IO.ofExcept (Resolved.steps input [retry] [] [⟨"main", "left"⟩]) |
      throw (IO.userError "expected one remaining step")
    match refused : start.push first with
    | .ok _ => throw (IO.userError "accepted missing provider")
    | .error _ =>
      match kept : start.push remaining with
      | .error why => throw (IO.userError why.reason)
      | .ok subset =>
        let failed := ((SelectorCoverage.noneRefused start).record refused).advance kept
        let survivor ← IO.ofExcept ((edit subset).mapError (·.reason))
        let selected ← IO.ofExcept ((planEdits subset facts true true).mapError (·.2.reason))
        let stagedSubset := gate initialized (.plain chosen) attempts subset failed selected
        let verify := SelectorRealization.check initialized [chosen] [] attempts subset failed survivor
        IO.ofExcept (← stage root "subset" survivor.state fun tree => do
          IO.ofExcept (stagedSubset tree)
          let ⟨proof⟩ ← IO.ofExcept (verify tree)
          have _disjoint : ∀ m ∈ failed.moves, SelectorCoverage.key m ∉ subset.moves.map SelectorCoverage.key :=
            fun _ mem => proof.noLeak mem
          return .ok ())
        let leak ← stage root "leak" edits.state fun tree => do
          let _ ← IO.ofExcept (strict tree)
          return stagedSubset tree
        if leak.isOk || (← (root / "leak").pathExists) then
          throw (IO.userError "published output including the refused owner")

public def main : IO Unit :=
  IO.FS.withTempDir suite
