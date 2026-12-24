module

import Checker.Startup.Transfer
import Checker.Graph.Trace
import Checker.Reference
public import Checker.Selector.Coverage
import Checker.Selector.Readback
import Checker.Selector.Resolution
import Checker.Selector.Output
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

open Debundle.Request EsmSplit

namespace Debundle.Checker

open Resolved SelectorReadback

private def entry := "entry.mjs"

private def member (path binding readable : String) : SelectorCandidates.ModuleSpec :=
  { path, spec := { imports := some #[], members := #[{ name := some readable, binding := { name := binding } }] } }

private def resolve (source : String) (modules : Array SelectorCandidates.ModuleSpec)
    (mode : AuthoredSpec.UnassignedMode := .inlineInEntry) :
    Except String (GraphInput × ChunkPlacement × SelectorOutput.Receipt) := do
  let parsed ← NativeJs.resolveSource source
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
  unless swapped.all (SelectorResolution.placed input wrong #[pattern] swapped) do
    throw (IO.userError "expected matching placement")
  if swapped.all (SelectorResolution.witnessed input entry) then
    throw (IO.userError "accepted binding b at ordinal 0 which declares a")

private def prefixWitness : IO Unit := do
  let modules : Array SelectorCandidates.ModuleSpec := #[{
    path := "startup"
    spec := { imports := some #[], throughMatch := some "export const last = 3;" }
  }]
  let source := "export const a = 1, b = 2; import './effect.mjs'; export { b as alias }; export const c = 3; const d = 4;"
  let (input, chunk, receipt) ← IO.ofExcept (resolve source modules)
  let checked ← IO.ofExcept (SelectorResolution.certify input modules chunk receipt)
  let taken := SelectorResolution.claimed input entry checked.index [] receipt.hits
  unless taken.size == 3 && [0, 1, 4].all taken.contains && checked.remaining == [5] do
    throw (IO.userError "prefix claims must include exported declarations and exclude module metadata")
  let [hit] := receipt.hits | throw (IO.userError "expected one prefix endpoint")
  if SelectorResolution.witnessed input entry { hit with ordinal := 3 } then
    throw (IO.userError "accepted a named export list as a prefix endpoint")
  -- A forged placement cannot move metadata or leave a declaration behind.
  for (i, owner) in [(2, some "startup"), (3, some "startup"), (1, none)] do
    let units := chunk.placement.ownership.units.set! i ⟨i, owner⟩
    let wrong := { chunk with placement := { chunk.placement with ownership := { chunk.placement.ownership with units } } }
    let .error why := SelectorResolution.certify input modules wrong receipt |
      throw (IO.userError "accepted incorrect startup prefix ownership")
    unless why.contains "differs from structural decisions" do throw (IO.userError why)

private def prefixSeriesWitness : IO Unit := do
  let prelude : SelectorCandidates.ModuleSpec := {
    path := "prelude"
    spec := { imports := some #[], throughMatch := some "opaquePrelude(seed.prelude);" }
  }
  let first : SelectorCandidates.ModuleSpec := {
    path := "first"
    spec := { imports := some #[.module "prelude"], sourceMatches := #[{
      matchSource := "const first = seed.first;"
      kind := .bindings ⟨.local "first", #[]⟩ }] }
  }
  let second : SelectorCandidates.ModuleSpec := {
    path := "second"
    spec := { imports := some #[.module "prelude"], sourceMatches := #[{
      matchSource := "const second = seed.second;"
      kind := .bindings ⟨.local "second", #[]⟩ }] }
  }
  let continuation : SelectorCandidates.ModuleSpec := {
    path := "continuation"
    spec := { imports := some #[.module "prelude"], throughMatch := some "const final = seed.final;" }
  }
  -- Match the canonical path order used by the authored spec loader. Endpoint
  -- placement must still follow source ordinals, not this module ordering.
  let modules := #[continuation, first, prelude, second]
  let source := "const seed = { prelude: 1, first: 2, second: 3, continuation: 4, final: 5, tail: 6 }; opaquePrelude(seed.prelude); const first = seed.first; export { first as exposed }; const second = seed.second; const opaqueContinuation = seed.continuation; const final = seed.final; export { final, tail }; import './kept.mjs'; const tail = seed.tail;"
  let (input, chunk, receipt) ← IO.ofExcept (resolve source modules)
  let checked ← match SelectorResolution.certify input modules chunk receipt with
    | .ok checked => pure checked
    | .error why =>
      let labels targets :=
        targets.map fun target => (target.owner, target.selectorIndex, target.throughLeading)
      throw (IO.userError s!"ordered series certification failed: {why}; hits={labels (receipt.hits.map (·.target))}; targets={labels (SelectorResolution.targets modules)}")
  unless chunk.placement.ownership.units.map (·.owner) ==
      #[some "prelude", some "prelude", some "first", none, some "second", some "continuation",
        some "continuation", none, none, none] do
    throw (IO.userError "certification changed ordered through spans, explicit owners or metadata")
  unless checked.remaining == [9] do
    throw (IO.userError s!"through span certification claimed residual units {checked.remaining}")
  let badUnits := chunk.placement.ownership.units.set! 3 ⟨3, some "continuation"⟩
  let wrong := { chunk with placement := { chunk.placement with
    ownership := { chunk.placement.ownership with units := badUnits } } }
  let .error why := SelectorResolution.certify input modules wrong receipt |
    throw (IO.userError "accepted an owned export metadata unit inside a later through span")
  unless why.contains "differs from structural decisions" do throw (IO.userError why)

  let helperSource := "const seed = { early: 1, middle: 2, continuation: 3 }; const early = seed.early + hidden(); const middle = seed.middle; opaqueContinuation(seed.continuation); function hidden() { return 42; } export { early, middle }; import './kept.mjs'; tail();"
  let helperPrelude := { prelude with spec := { prelude.spec with throughMatch := some "const early = seed.early + hidden();" } }
  let helperMiddle := { first with spec := { first.spec with sourceMatches := #[{
    matchSource := "const middle = seed.middle;"
    kind := .bindings ⟨.local "middle", #[]⟩ }] } }
  let helperContinuation := { continuation with spec := { continuation.spec with
    throughMatch := some "opaqueContinuation(seed.continuation);"
    privateHelpers := true } }
  let helperModules := #[helperContinuation, helperMiddle, helperPrelude]
  let (helperInput, _, _) ← IO.ofExcept (resolve helperSource helperModules)
  let parsed ← IO.ofExcept (NativeJs.resolveSource helperSource)
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 helperSource.toUTF8)
  let spec : SelectorCandidates.ChunkProgram := {
    chunk := "main", program := parsed.program, modules := helperModules, mode := .inlineInEntry
    sourceSha256 := some digest, importOrder := helperModules.map (·.path)
    chunkImports := some (helperModules.map fun module => .module module.path) }
  let ((resolvedModules, _, _), _) ← IO.ofExcept (SelectorResolution.resolveStages helperInput entry spec)
  let some resolvedContinuation := resolvedModules.find? (·.path == "continuation") |
    throw (IO.userError "private helper resolution dropped the continuation owner")
  unless !resolvedContinuation.spec.members.any (·.binding.name == "hidden") do
    throw (IO.userError "private helper expansion reassigned an earlier through owner to the continuation")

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
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  -- A valid one-owner program still fails coverage for the original two owners.
  for subset in [#[direct], #[structural]] do
    let (_, other, _) ← IO.ofExcept (resolve source subset)
    let steps ← IO.ofExcept (Resolved.steps input [other] [])
    let (run, _) ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
    if (SelectorCoverage.check [checked] run).isOk then
      throw (IO.userError "accepted a partial selector layout")
  let (_, partialChunk, emptyReceipt) ← IO.ofExcept (resolve source #[direct])
  if (SelectorResolution.certify input modules partialChunk hits).isOk then
    throw (IO.userError "lost structural owner while retaining the direct pin")
  if (SelectorResolution.certify input modules partialChunk emptyReceipt).isOk then
    throw (IO.userError "lost structural owner and its resolver evidence")

private def controls : IO Unit := do
  let (input, chunk, _) ← IO.ofExcept (resolve "const a = 7; const b = 7; export const result = a + b;"
    #[member "left" "a" "a", member "right" "b" "b"])
  for rows in [chunk.placement.members.pop, chunk.placement.members.push []] do
    let malformed := { chunk with placement := { chunk.placement with members := rows } }
    match Resolved.steps input [malformed] [] with
    | .error why => unless why.contains "member row count" do throw (IO.userError why)
    | .ok _ => throw (IO.userError "planner accepted a misaligned member table")
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [])
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let (batch, _) ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
  let ops := operations steps
  let _ ← IO.ofExcept (check [chunk] batch.moves ops batch.state)
  unless batch.moves.map (·.operation.units) == [[0], [1]] do
    throw (IO.userError "expected two singleton owners")
  -- Alter only the original owner rows. The accepted moves and the graph
  -- (including both equal-valued declarations) still agree with each other.
  let ownership := chunk.placement.ownership
  let stale := { ownership with units := #[⟨0, some "right"⟩, ⟨1, some "left"⟩, ⟨2, none⟩] }
  let swapped := { chunk with placement := { chunk.placement with ownership := stale } }
  if (check [swapped] batch.moves ops batch.state).isOk then
    throw (IO.userError "swapped resolver ordinals passed with an unchanged graph")
  if (check [chunk] batch.moves (operations (steps.map fun step => { step with moves := step.moves.reverse })) batch.state).isOk then
    throw (IO.userError "batch assembly reordered the accepted owners")

open CoreJS CoreJS.LinkedBehavior

/-- Read the printed and restored modules, including their generated export
names. A different graph with its own valid startup and syntax must still
answer to the original resolver rows before the directory is promoted. -/
private def physical (root : System.FilePath) (expected chosen : ChunkPlacement)
    (input : GraphInput) (label : String) (shouldPass : Bool) : IO Unit := do
  let steps ← IO.ofExcept (Resolved.steps input [chosen] [])
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let (run, _) ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
  let edits := renames run.moves
  let facts (file : GraphModule) := RenameFacts.ofNodes file.nodes
  let names ← IO.ofExcept ((edits.foldlM Names.push (unchanged run.state facts (renameClaims edits))).mapError
    (·.reason))
  let state := names.state
  let [part] := state.checked.parts | throw (IO.userError "expected one source")
  unless names.kept.size == 2 && steps.length == 1 do
    throw (IO.userError "expected two renamed exports from one chunk")
  let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨entry, part.modules⟩ state.checked.nodes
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
    if exactRun : state.layout.strength = .allOutcomes then
      let .ok link := checkLink state.installed | throw (IO.userError "original did not link")
      let ⟨completed⟩ ← IO.ofExcept (ReferenceRun.of link state.promises (display := state.startupDisplay)).certificate
      let target ← IO.ofExcept state.layout.link
      let ⟨matched⟩ ← IO.ofExcept (checkStartup completed ⟨⟨link, target⟩, state.layout.proof⟩ exactRun)
      have _startup := state.readback (placementOnly := false) read installed (fun _ => matched)
      let ops := operations steps
      let _ ← IO.ofExcept (check [chosen] run.moves ops state)
      return (check [expected] run.moves ops state).map fun _ => ()
    else
      throw (IO.userError "expected exact startup evidence")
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

/-- Both statements have exactly the same syntax. In one atomic batch the
second move selects from the module just created by the first move. -/
private def nested : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource "7; 7; export const result = 7;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let group : MoveOperation := ⟨entry, "pair.mjs", [0, 1], .declared []⟩
  let takeOne (ordinal : Nat) : MoveOperation := ⟨group.target, "single.mjs", [ordinal], .declared []⟩
  let split (ordinal : Nat) := do
    -- Keep both schedules in original order, regardless of which file runs first.
    let targets := [group.target, (takeOne ordinal).target]
    let order := if ordinal == 0 then targets.reverse else targets
    IO.ofExcept ((initial.apply (.batch [group, takeOne ordinal] [(entry, order)]) []).mapError (·.reason))
  let left ← split 0
  let right ← split 1
  let verify := PlacementIntent.check initial.before input.widths [group, takeOne 0]
  let _ ← IO.ofExcept (verify left.checked.program)
  if (verify right.checked.program).isOk then
    throw (IO.userError "nested batch exchanged identical statements at different original ordinals")

end Debundle.Checker

namespace Debundle.Checker
open Resolved SelectorReadback

deriving instance DecidableEq for EsmSplit.ResolvedUnit, EsmSplit.ResolvedOwnership,
  Resolved.ImportEntry, Resolved.Placement, ChunkPlacement, Move

private def checkOriginDiagnostics : IO Unit := do
  let js := "export function run(){return 1}"
  let parsed ← IO.ofExcept (NativeJs.resolveSource js)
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
  let parsed ← IO.ofExcept (NativeJs.resolveSource js)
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
  Debundle.Checker.prefixWitness
  Debundle.Checker.prefixSeriesWitness
  Debundle.Checker.anonymousWitness
  Debundle.Checker.omissions
  Debundle.Checker.controls
  Debundle.Checker.renamedOwners
  Debundle.Checker.nested
