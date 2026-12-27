module

import Checker.Ownership.Realization
import Checker.Graph.Emit
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import NativeJS.Input

open SplitPlan Debundle.Checker
open Resolved SelectorReadback SelectorRealization ModuleFiles

private def entry := "entry.mjs"

private def pin (path binding readable : String) : SelectorCandidates.ModuleSpec :=
  { path, spec := { imports := some #[], members := #[{ name := some readable, binding := { name := binding } }] } }

/-- Exercise the printer and independent parser before deciding publication. -/
private def stage (root : System.FilePath) (label : String) (author : GraphState)
    (verify : Readback → IO (Except String Unit)) : IO (Except String Unit) := do
  let parts ← author.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (Debundle.Checker.GraphEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  certifyOutput parts (root / label) (root / "work") verify

/-- Invoke the production callback with a successful logical-program
comparison. The physical checker must still validate the staged files. -/
private def gate {ps input initial existing}
    (initialized : LinkedGraph.init ps entry input = .ok initial)
    (chosen : SelectorResolution.Checked input)
    (run : Selection initial existing)
    (plan : Plan run facts true) (tree : Readback) : Except String Unit := do
  let ⟨covered⟩ ← SelectorCoverage.check [chosen] run
  let ⟨agree⟩ ← SelectorReadback.check [chosen.chunk] run.moves
    (Resolved.ChunkPlan.layout run.steps.toList).moves plan.names.state
  if kept : SelectorResolution.retained [chosen] run.moves = true then
    let ⟨proof⟩ ← SelectorRealization.stage initialized plan covered agree kept tree _ rfl
      (fun _ => GraphRealization.check input initial plan.names.state tree)
    have _installed := proof.installed
    return ()
  throw "wrong selector"

private def sharedDeclaration (root : System.FilePath) : IO Unit := do
  let source := "const {x:a, y:b} = {x:1, y:2}; export const result = a + b;"
  let parsed ← IO.ofExcept (NativeJS.resolveSource source)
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
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [])
  match initialized : LinkedGraph.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    let run ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
    let plan ← IO.ofExcept ((planEdits run facts true).mapError (·.2.reason))
    let staged := gate initialized chosen run plan
    IO.ofExcept (← stage root "pair" plan.names.state (fun tree => pure (staged tree)))
    let printed ← IO.FS.readFile (root / "pair" / "main/pair.mjs")
    unless printed.contains "first" && printed.contains "second" do
      throw (IO.userError "missing authorized aliases on the same unit")

private def suite (root : System.FilePath) : IO Unit := do
  sharedDeclaration root
  let source := "const a = 7; const b = 7; function tag(strings) { return 1; } export const result = a + b + tag`x`;"
  let modules := #[pin "left" "a" "first", pin "right" "b" "second"]
  let parsed ← IO.ofExcept (NativeJS.resolveSource source)
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)
  let spec : SelectorCandidates.ChunkProgram :=
    { chunk := "main", program := parsed.program, modules, importOrder := modules.map (·.path),
      chunkImports := some #[.module "left", .module "right"], sourceSha256 := some digest }
  let (placement, receipt) ← IO.ofExcept ((SelectorOutput.resolveChunkWithDiagnostics spec).mapError (·.reason))
  let chunk : ChunkPlacement := { chunk := "main", file := entry, placement }
  let chosen ← IO.ofExcept (SelectorResolution.certify input modules chunk receipt)
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [])
  match initialized : LinkedGraph.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    let run ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
    let plan ← IO.ofExcept ((planEdits run facts true).mapError (·.2.reason))
    let staged := gate initialized chosen run plan
    let edits := plan.names
    IO.ofExcept (← stage root "all" edits.state fun tree => do
      let layout ← IO.ofExcept (Resolved.complete [chunk] [])
      let ⟨declared⟩ ← IO.ofExcept (checkDeclarations [⟨entry, spec, !chosen.remaining.isEmpty⟩] [] layout)
      let ⟨read⟩ ← IO.ofExcept (checkRequests layout tree)
      have _ := declared.emitted read
      let _ ← IO.ofExcept (checkFiles [chosen] tree)
      if (checkFiles [chosen, chosen] tree).isOk then
        throw (IO.userError "accepted duplicate owner destinations")
      if (checkFiles [chosen] { tree with files := tree.files.insert "stale.mjs" parsed.program }).isOk then
        throw (IO.userError "accepted an unrequested output")
      if (checkFiles [chosen] { tree with files := tree.files.erase "main/right.mjs" }).isOk then
        throw (IO.userError "accepted a missing owner")
      -- The two equal constants commute. Only the exact request order
      -- distinguishes these layouts, including extra bare edges.
      for row in ( [[.module "right", .module "left"], [.module "left"],
          [.module "left", .module "right", .module "extra"]] : List (List Resolved.ImportEntry)) do
        let changed := { chunk with placement := { placement with chunkImports := some row } }
        let other ← IO.ofExcept (Resolved.complete [changed] [])
        if (checkDeclarations [⟨entry, spec, !chosen.remaining.isEmpty⟩] [] other).isOk then
          throw (IO.userError "resolver changed the authored requests")
        if (checkRequests other tree).isOk then
          throw (IO.userError "accepted a different authored entry row")
      let entrySource ← IO.FS.readFile (tree.directory / entry)
      for (source, same) in [(entrySource ++ "\nimport './main/left.mjs';", true),
          ("import './main/right.mjs';\n" ++ entrySource, false)] do
        let repeated ← IO.ofExcept (NativeJS.resolveSource source)
        unless (checkRequests layout { tree with files := tree.files.insert entry repeated.program }).isOk == same do
          throw (IO.userError "a repeated request counts at its first declaration only")
      let redirect ← IO.ofExcept (NativeJS.resolveSource "import './right.mjs'; export const first = 7;")
      let changed := {tree with files := tree.files.insert "main/left.mjs" redirect.program}
      if (checkRequests layout changed).isOk then
        throw (IO.userError "accepted a bare request in an explicitly empty owner")
      IO.ofExcept (staged tree)
      -- The old name restores to the same identity as its alias. Reject the
      -- stale spelling on the physical side, before trusting restoration.
      let path := "main/left.mjs"
      let printed ← IO.FS.readFile (tree.directory / path)
      unless printed.contains "first" do throw (IO.userError "missing physical alias")
      let stale ← IO.ofExcept (NativeJS.resolveSource (printed.replace "first" "a"))
      let tampered := { tree with files := tree.files.insert path stale.program }
      if (staged tampered).isOk then throw (IO.userError "accepted stale physical spelling")
      let changed ← IO.ofExcept (NativeJS.resolveSource (printed.replace "7" "8"))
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
    -- Fault injection only: production plans carry exact request equality.
    let checkLog := fun (rows : Array Resolved.Rename) => do
      let label := fun (r : Resolved.Rename) => (r.chunk, r.owner, r.operation)
      unless rows.toList.map label == (renames run.moves).map label do
        throw "unexpected rename log"
    let mislabeled ← IO.ofExcept (([{ a with owner := b.owner }, b].foldlM Names.push
      (unchanged run.state facts (renameClaims (renames run.moves)))).mapError (·.reason))
    let stale ← stage root "label" mislabeled.state fun tree => do
      IO.ofExcept (staged tree)
      pure (checkLog mislabeled.kept)
    unless (stale matches .error "unexpected rename log") && !(← (root / "label").pathExists) do
      throw (IO.userError "accepted stale owner label with unchanged operation")
    let changed := { a with operation := { a.operation with to := "other" } }
    let wrong ← IO.ofExcept (([changed, b].foldlM Names.push
      (unchanged run.state facts (renameClaims (renames run.moves)))).mapError (·.reason))
    let bad ← stage root "changed" wrong.state fun tree => do
      let _ ← IO.ofExcept (GraphRealization.check input initial wrong.state tree)
      if (staged tree).isOk then throw (IO.userError "changed physical alias passed")
      pure (checkLog wrong.kept)
    unless (bad matches .error "unexpected rename log") && !(← (root / "changed").pathExists) do
      throw (IO.userError "accepted a different alias plan")

public def main : IO Unit :=
  IO.FS.withTempDir suite
