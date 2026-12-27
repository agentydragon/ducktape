module

import Checker.Startup.Checkpoint
import Checker.Graph.Layout
import Checker.Graph.Trace
import Checker.Startup.Reference
public import Checker.Ownership.Coverage
import Checker.Ownership.Readback
import Checker.Ownership.Receipt
import Checker.Ownership.Claims
import Checker.Ownership.Candidate
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import CoreJS.Modules.ConstructedOutput
import Checker.Graph.Emit
import SplitPlan.ModuleFiles
import NativeJS.Input

open Debundle.Request SplitPlan

namespace Debundle.Checker

open Resolved SelectorReadback

private def entry := "entry.mjs"

private def member (path binding readable : String) : SelectorCandidates.ModuleSpec :=
  { path, spec := { imports := some #[], members := #[{ name := some readable, binding := { name := binding } }] } }

private def resolve (source : String) (modules : Array SelectorCandidates.ModuleSpec)
    (mode : AuthoredSpec.UnassignedMode := .inlineInEntry) :
    Except String (GraphInput × ChunkPlacement × SelectorOutput.Receipt) := do
  let parsed ← NativeJS.resolveSource source
  let program := parsed.program
  let input ← ({} : GraphInput).push (← GraphModule.fromAST entry program)
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)
  let (placement, hits) ← (SelectorOutput.resolveChunkWithDiagnostics
    { chunk := "main", program, modules, mode, sourceSha256 := some digest
      chunkImports := some ((modules.map (·.path) ++ mode.catchall.toArray).map (.module ·))
      importOrder := modules.map (·.path) ++ mode.catchall.toArray }).mapError (·.reason)
  return (input, { chunk := "main", file := entry, placement }, hits)

private def unclaimedWitness : IO Unit := do
  let modules := #[member "left" "a" "first"]
  for mode in [AuthoredSpec.UnassignedMode.inlineInEntry, .catchallFile "rest"] do
    let (input, chunk, receipt) ← IO.ofExcept (resolve "const a=1,b=2,c=3; export {c};" modules mode)
    let certify := fun placement => SelectorResolution.certify input modules { chunk with placement } receipt
    let original := chunk.placement
    let checked ← IO.ofExcept (certify original)
    unless checked.remaining == [1, 2] do throw (IO.userError "wrong unclaimed declarators")
    -- Preserve the requested owners and pin. Moving b into left would take
    -- an extra unit. An alias on b alone would disappear in inline mode.
    let ownership := { original.ownership with units := original.ownership.units.set! 1 ⟨1, some "left"⟩ }
    let members := original.members.set! 1 [("b", "second")]
    for wrong in [{ original with ownership }, { original with members }] do
      let .error why := certify wrong | throw (IO.userError "accepted an extra owner or alias on b")
      unless why.contains "unclaimed executable unit 1" do throw (IO.userError why)

private def structuralWitness : IO Unit := do
  let pattern : SelectorCandidates.ModuleSpec := {
    path := "part"
    spec := { imports := some #[], sourceMatches := #[{
      matchSource := "const local = 5;"
      kind := .bindings ⟨.detailed "local" (some "first"), #[]⟩ }] }
  }
  let (input, chunk, hits) ← IO.ofExcept (resolve "const a = 5; const b = 9;" #[pattern])
  let _ ← IO.ofExcept (SelectorResolution.certify input #[pattern] chunk hits)
  let wrong := { chunk with placement := { chunk.placement with members := #[[("b", "first")], []] } }
  let .error why := SelectorResolution.certify input #[pattern] wrong hits
    | throw (IO.userError "accepted a substituted structural binding")
  unless why.contains "differs from structural decisions" do throw (IO.userError why)
  -- Preserve the target and ordinal; change both dependent records together.
  let swapped := hits.hits.map fun hit => { hit with binding := some "b" }
  unless swapped.all (SelectorResolution.placed wrong) do throw (IO.userError "expected matching placement")
  if swapped.all (SelectorResolution.witnessed input entry) then
    throw (IO.userError "accepted binding b at ordinal 0 which declares a")

private def anonymousWitness : IO Unit := do
  let modules : Array SelectorCandidates.ModuleSpec := #[{
    path := "part"
    spec := { imports := some #[], sourceMatches := #[{ matchSource := "5;", kind := .claimStatement none }] }
  }]
  let (input, chunk, receipt) ← IO.ofExcept (resolve "5; 9; const a=1,b=2;" modules)
  let _ ← IO.ofExcept (SelectorResolution.certify input modules chunk receipt)
  let [hit] := receipt.hits | throw (IO.userError "expected one anonymous hit")
  if SelectorResolution.witnessed input entry { hit with ordinal := 2 } then
    throw (IO.userError "a split declaration witnessed an anonymous claim")
  let (_, other, different) ← IO.ofExcept (resolve "9; 5; const a=1,b=2;" modules)
  if (SelectorResolution.certify input modules other different).isOk then
    throw (IO.userError "accepted an anonymous claim from another source at a real ordinal")

private def omissions : IO Unit := do
  let structural : SelectorCandidates.ModuleSpec := {
    path := "left"
    spec := { imports := some #[], sourceMatches := #[{ matchSource := "const first = 5;", kind := .bindings ⟨.local "first", #[]⟩ }] }
  }
  let direct := member "right" "b" "second"
  let modules := #[structural, direct]
  let source := "const a = 5; const b = 9; export const result = a + b;"
  let (input, chunk, hits) ← IO.ofExcept (resolve source modules)
  let checked ← IO.ofExcept (SelectorResolution.certify input modules chunk hits)
  let initial ← IO.ofExcept (LinkedGraph.init [] entry input)
  -- A valid one-owner program still fails coverage for the original two owners.
  for subset in [#[direct], #[structural]] do
    let (_, other, _) ← IO.ofExcept (resolve source subset)
    let steps ← IO.ofExcept (Resolved.steps input [other] [])
    let run ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
    if (SelectorCoverage.check [checked] run).isOk then
      throw (IO.userError "accepted a partial selector layout")
  let (_, partialChunk, emptyReceipt) ← IO.ofExcept (resolve source #[direct])
  if (SelectorResolution.certify input modules partialChunk hits).isOk then
    throw (IO.userError "lost structural owner while retaining the direct pin")
  if (SelectorResolution.certify input modules partialChunk emptyReceipt).isOk then
    throw (IO.userError "lost structural owner and its resolver evidence")

private def claimDeclarations : IO Unit := do
  let source := "import {x as local} from './dep.mjs'; const a = local; export {a};"
  let (input, chunk, _) ← IO.ofExcept (resolve source #[member "part" "a" "first"])
  let _ ← IO.ofExcept (Resolved.steps input [chunk] [])
  -- Claims must name declarations, even on an otherwise unselected row.
  -- Only the import itself gets the suggestion to move a user instead.
  for (i, name, message) in [(0, "local", "cannot move import binding `local`"),
      (1, "local", "does not declare `local`"), (2, "a", "does not declare `a`")] do
    let rows := chunk.placement.members.set! i [(name, "first")]
    let invalid := { chunk with placement := { chunk.placement with members := rows } }
    let .error why := Resolved.steps input [invalid] []
      | throw (IO.userError s!"accepted a claim on {name} at unit {i}")
    unless why.contains message do throw (IO.userError why)

/-- An import-only row consumes a request ID, but no move position. -/
private def refusedAfterImports : IO Unit := do
  let (input, chunk, _) ← IO.ofExcept (resolve
    "import './dep.mjs'; export function load() { return import('./main/loader.mjs'); }"
    #[member "loader" "load" "load"])
  let dep ← IO.ofExcept (NativeJS.resolveSource "export const x = 0;")
  let input ← IO.ofExcept (input.push (← IO.ofExcept (GraphModule.fromAST "dep.mjs" dep.program)))
  let initial ← IO.ofExcept (LinkedGraph.init [] entry input)
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [])
  let steps := { moves := [], imports := ("dep.mjs", []) : ChunkPlan } :: steps
  let .error why := execute initial [] steps | throw (IO.userError "moved a dynamic import onto its own target")
  unless why.refusal.implicated == some [1] && why.refusal.reason.contains "requested by import()" do
    throw (IO.userError why.refusal.reason)
  let fields := (Receipt.Outcome.refused (Receipt.batch steps)).fields
  let some moves := fields.lookup "batchMoves" | throw (IO.userError "missing refused moves")
  let id ← IO.ofExcept (do (← moves.getArrVal? 0).getObjValAs? Nat "id")
  unless id == 2 && (fields.lookup "checks").isNone do
    throw (IO.userError "refusal lost the import row or reported an accepted check")

private def controls : IO Unit := do
  let (input, chunk, _) ← IO.ofExcept (resolve "const a = 7; const b = 7; export const result = a + b;"
    #[member "left" "a" "a", member "right" "b" "b"])
  for rows in [chunk.placement.members.pop, chunk.placement.members.push []] do
    let malformed := { chunk with placement := { chunk.placement with members := rows } }
    match Resolved.steps input [malformed] [] with
    | .error why => unless why.contains "member row count" do throw (IO.userError why)
    | .ok _ => throw (IO.userError "planner accepted a misaligned member table")
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [])
  let initial ← IO.ofExcept (LinkedGraph.init [] entry input)
  let run ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
  let moves := (Resolved.ChunkPlan.layout steps).moves
  let _ ← IO.ofExcept (check [chunk] run.moves moves run.state)
  unless run.moves.map (·.operation.units) == [[0], [1]] do
    throw (IO.userError "expected two singleton owners")
  -- Alter only the original owner rows. The accepted moves and the graph
  -- (including both equal-valued declarations) still agree with each other.
  let ownership := chunk.placement.ownership
  let stale := { ownership with units := #[⟨0, some "right"⟩, ⟨1, some "left"⟩, ⟨2, none⟩] }
  let swapped := { chunk with placement := { chunk.placement with ownership := stale } }
  if (check [swapped] run.moves moves run.state).isOk then
    throw (IO.userError "swapped resolver ordinals passed with an unchanged graph")
  if (check [chunk] run.moves
      (Resolved.ChunkPlan.layout (steps.map fun step => { step with moves := step.moves.reverse })).moves
      run.state).isOk then
    throw (IO.userError "layout assembly reordered the accepted owners")

open CoreJS CoreJS.LinkedBehavior

/-- Read the printed and restored modules, including their generated export
names. A different graph with its own valid startup and syntax must still
answer to the original resolver rows before the directory is promoted. -/
private def physical (root : System.FilePath) (expected chosen : ChunkPlacement)
    (input : GraphInput) (label : String) (shouldPass : Bool) : IO Unit := do
  let steps ← IO.ofExcept (Resolved.steps input [chosen] [])
  let initial ← IO.ofExcept (LinkedGraph.init [] entry input)
  let run ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
  let edits := renames run.moves
  let facts (file : GraphModule) := RenameFacts.ofNodes file.nodes
  let names ← IO.ofExcept ((edits.foldlM Names.push (unchanged run.state facts (renameClaims edits))).mapError
    (·.reason))
  let state := names.state
  let [part] := state.checked.parts | throw (IO.userError "expected one source")
  unless names.kept.size == 2 && steps.length == 1 do
    throw (IO.userError "expected two renamed exports from one chunk")
  let programs ← IO.ofExcept (Debundle.Checker.GraphEmit.corePrograms ⟨entry, part.modules⟩ state.checked.nodes
    part.file.source (some entry) part.renames.display)
  let output : ModuleFiles.OutputPart :=
    { programs, source := part.file.source, sourceNodes := part.file.nodes, renames := part.renames }
  let out := root / label
  let verdict ← ModuleFiles.certifyOutput [output] out (root / (label ++ "-work")) fun tree => do
    let restored := tree.files.foldl (init := {}) fun (acc : ESTree.Files) name p =>
      acc.insert name (restoreProgram part.renames.restore (· != entry) name p)
    let actual := ConstructedOutput.decodeConstructedOutput restored state.checked.program
    let ⟨read⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual state.checked.program)
    let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
    let ⟨completed⟩ ← IO.ofExcept
      (ReferenceRun.of state.originalLink state.promises (display := state.startupDisplay)).certificate
    have matched := completed.transfer
      fun r => (state.layout.certified.before _ completed.1 state.startupDisplay r).mp
    have _startup := state.readback (placementOnly := false) read installed (fun _ => ⟨_, _, matched⟩)
    let moves := (Resolved.ChunkPlan.layout steps).moves
    let _ ← IO.ofExcept (check [chosen] run.moves moves state)
    return (check [expected] run.moves moves state).map fun _ => ()
  match verdict with
  | .ok () => unless shouldPass do throw (IO.userError "swapped owners were published")
  | .error reason =>
    unless !shouldPass && reason == "accepted selector moves differ from resolved ownership" do
      throw (IO.userError reason)
  unless (← out.pathExists) == shouldPass do throw (IO.userError "unexpected publication result")

private def renamedOwners : IO Unit := do
  let some tmp ← IO.getEnv "TEST_TMPDIR" | throw (IO.userError "missing test directory")
  let root := System.FilePath.mk tmp
  let source := "const a = 7; const b = 7; export const result = a + b;"
  let pins := #[member "left" "a" "first", member "right" "b" "second"]
  let (input, expected, hits) ← IO.ofExcept (resolve source pins)
  let (_, swapped, _) ← IO.ofExcept (resolve source #[member "left" "b" "first", member "right" "a" "second"])
  let checked ← IO.ofExcept (SelectorResolution.certify input pins expected hits)
  let stale := { expected with placement := { expected.placement with ownership :=
    { expected.placement.ownership with units := #[⟨1, some "left"⟩, ⟨0, some "right"⟩, ⟨2, none⟩] } } }
  let (_, alias, _) ← IO.ofExcept (resolve source #[member "left" "a" "second", member "right" "b" "first"])
  for bad in [swapped, stale, alias] do
    let .error reason := SelectorResolution.certify input pins bad hits |
      throw (IO.userError "a different resolution passed against fixed authored pins")
    unless reason == "main::left: binding a has stale resolved ownership or alias at source ordinal 0" do
      throw (IO.userError reason)
  let moves := (← IO.ofExcept (Resolved.steps input [alias] [])).flatMap (·.moves)
  if SelectorResolution.retained [checked] moves then
    throw (IO.userError "accepted an alias swap after conversion")
  physical root expected expected input "requested" true
  physical root expected swapped input "swapped" false

/-- Both statements have exactly the same syntax. In one atomic layout the
second move selects from the module just created by the first move. -/
private def nested : IO Unit := do
  let parsed ← IO.ofExcept (NativeJS.resolveSource "7; 7; export const result = 7;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (LinkedGraph.init [] entry input)
  let group (ordinal : Nat) : MoveOperation := ⟨entry, "pair.mjs", [1 - ordinal], []⟩
  let takeOne (ordinal : Nat) : MoveOperation := ⟨entry, "single.mjs", [ordinal], []⟩
  let split (ordinal : Nat) := do
    -- Keep both schedules in original order, regardless of which file runs first.
    let targets := [(group ordinal).target, (takeOne ordinal).target]
    let order := if ordinal == 0 then targets.reverse else targets
    IO.ofExcept ((LinkedGraph.applyLayout initial
      { moves := [group ordinal, takeOne ordinal], imports := [(entry, order)] } []).mapError (·.reason))
  let left ← split 0
  let right ← split 1
  let verify := PlacementIntent.check initial.before input.widths [group 0, takeOne 0]
  let _ ← IO.ofExcept (verify left.checked.program)
  if (verify right.checked.program).isOk then
    throw (IO.userError "layout exchanged identical statements at different original ordinals")

end Debundle.Checker

namespace Debundle.Checker
open Resolved SelectorReadback

deriving instance DecidableEq for SplitPlan.ResolvedUnit, SplitPlan.ResolvedOwnership,
  Resolved.ImportEntry, Resolved.Placement, ChunkPlacement, Move

private def checkOriginDiagnostics : IO Unit := do
  let js := "export function run(){return 1}"
  let parsed ← IO.ofExcept (NativeJS.resolveSource js)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let files ← IO.ofExcept (({} : GraphInput).push file)
  let specFor := fun binding =>
    let m := member "owner" binding binding
    ({ chunk := "main", program := parsed.program, mode := .inlineInEntry
       modules := #[{m with spec := {m.spec with privateHelpers := true}}], importOrder := #["owner"]
       sourceSha256 := some (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 js.toUTF8)) } :
       SelectorCandidates.ChunkProgram)
  let missing : SelectorCandidates.ModuleSpec := {
    path := "owner"
    spec := { privateHelpers := true, sourceMatches := #[{
      matchSource := "function run(value) { return { result: EXPR }; }"
      kind := .bindings ⟨.local "run", #[]⟩ }] } }
  let spec := { specFor "run" with modules := #[missing] }
  let .error fromOrigins := SelectorResolution.certifyWithOriginsDetailed files entry spec |
    throw (IO.userError "missing selector certified")
  let some diagnostics := fromOrigins.selectorFailure | throw (IO.userError "missing selector diagnostics")
  unless diagnostics.compress.contains "no_match" do throw (IO.userError "lost original no-match outcome")
  let .error mismatch := SelectorResolution.certifyWithOriginsDetailed files "absent.mjs" (specFor "run") |
    throw (IO.userError "accepted origin from a different file")
  unless mismatch.reason == "main: selector decisions belong to another source" && mismatch.selectorFailure.isNone do
    throw (IO.userError mismatch.reason)

private def explicitOrInferred : IO Unit := do
  let js := "function h(){return 7;} function decoy(){return 7;} export function f(){return h();}"
  let parsed ← IO.ofExcept (NativeJS.resolveSource js)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let files ← IO.ofExcept (({} : GraphInput).push file)
  let f := member "owner" "f" "f"
  let inferH := { f with spec := { f.spec with privateHelpers := true } }
  let h : AuthoredSpec.Member := {name := none, binding := {name := "h", kind := some .function_declaration}}
  let pinH := {inferH with spec := {inferH.spec with members := inferH.spec.members.push h}}
  let decoy := member "other" "decoy" "decoy"
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 js.toUTF8)
  let one : SelectorCandidates.ModuleSpec → IO (List ChunkPlacement × List Move) := fun choice => do
    let spec : SelectorCandidates.ChunkProgram := {
      chunk := "main", program := parsed.program, modules := #[choice, decoy], mode := .inlineInEntry
      sourceSha256 := some digest, importOrder := #["owner", "other"]
      chunkImports := some #[.module "owner", .module "other"] }
    let result ← IO.ofExcept (SelectorResolution.certifyWithOrigins files entry spec)
    let chunks := [result.checked.chunk]
    let moves := (← IO.ofExcept (Resolved.steps files chunks [])).flatMap (·.moves)
    return (chunks, moves)
  let (c1, m1) ← one inferH
  let (c2, m2) ← one pinH
  if (c1,m1) = (c2,m2) then
    let a ← IO.ofExcept (requested c1 m1)
    let b ← IO.ofExcept (requested c2 m2)
    unless a == b && a.any (fun row => row.target == moduleTarget entry "main" "owner" && row.units == [0,2]) do
      throw (IO.userError "requested did not return exact shared owner ordinals")
  else throw (IO.userError "complete requested arguments distinguish these specs")

end Debundle.Checker

public def main : IO Unit := do
  Debundle.Checker.checkOriginDiagnostics
  Debundle.Checker.explicitOrInferred
  Debundle.Checker.unclaimedWitness
  Debundle.Checker.structuralWitness
  Debundle.Checker.anonymousWitness
  Debundle.Checker.omissions
  Debundle.Checker.claimDeclarations
  Debundle.Checker.refusedAfterImports
  Debundle.Checker.controls
  Debundle.Checker.renamedOwners
  Debundle.Checker.nested
