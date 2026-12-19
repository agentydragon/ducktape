module

import Operations.StartupTransfer
import Operations.GraphTrace
import Operations.Reference
public import Operations.SelectorCoverage
import Operations.SelectorRoutes
import Operations.SelectorReadback
import Operations.SelectorResolution
import Operations.SelectorOutput
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open Resolved SelectorReadback

private def entry := "entry.mjs"

private def member (path binding readable : String) : SelectorCandidates.ModuleSpec :=
  { path, spec := { members := #[{ name := some readable, binding := { name := binding } }] } }

private def resolve (source : String) (modules : Array SelectorCandidates.ModuleSpec)
    (mode : AuthoredSpec.UnassignedMode := .inlineInEntry) :
    Except String (GraphInput × ChunkPlacement × SelectorOutput.Receipt) := do
  let parsed ← NativeJs.resolveSource source
  let program := parsed.program
  let input ← ({} : GraphInput).push (← GraphModule.fromAST entry program)
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)
  let (placement, hits) ← (SelectorOutput.resolveChunkWithDiagnostics
    { chunk := "main", program, modules, mode, sourceSha256 := some digest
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
    spec := { sourceMatches := #[{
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
    spec := { sourceMatches := #[{ matchSource := "5;", kind := .claimStatement true none }] }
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
    spec := { sourceMatches := #[{ matchSource := "const first = 5;", kind := .bindings ⟨.local "first", #[]⟩ }] }
  }
  let direct := member "right" "b" "second"
  let modules := #[structural, direct]
  let source := "const a = 5; const b = 9; export const result = a + b;"
  let (input, chunk, hits) ← IO.ofExcept (resolve source modules)
  let checked ← IO.ofExcept (SelectorResolution.certify input modules chunk hits)
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let all := (← IO.ofExcept (Resolved.steps input [chunk] [] [])).flatMap (·.moves)
  -- Build an independently valid subset. Neither the accepted rows nor
  -- the graph tells us whether the caller authorized this exclusion.
  for omitted in ["left", "right"] do
    let exclude : List ChunkOwner := [⟨"main", omitted⟩]
    let steps ← IO.ofExcept (Resolved.steps input [chunk] [] exclude)
    let (run, _) ← IO.ofExcept ((execute initial [] false steps).mapError (·.refusal.reason))
    let _ ← IO.ofExcept (check [chunk] run.moves (operations false steps) run.state)
    unless run.moves.length == 1 && SelectorResolution.retained [checked] run.moves do
      throw (IO.userError "expected one valid surviving move")
    let verify := fun skipped attempted =>
      SelectorCoverage.check [checked] skipped attempted run (SelectorCoverage.noneRefused run)
    let _ ← IO.ofExcept (verify exclude run.moves)
    if (verify [] run.moves).isOk || (verify [] all).isOk || (verify exclude all).isOk then
      throw (IO.userError s!"accepted lost or excluded attempt for {omitted}")
  -- Force a real refusal, but on a different declaration under the
  -- requested owner's key. A key-only partition would accept this.
  let [first, second] := all | throw (IO.userError "expected two requests")
  let start := empty initial []
  let noMoves := fun skipped =>
    SelectorCoverage.check [checked] skipped [] start (SelectorCoverage.noneRefused start)
  let _ ← IO.ofExcept (noMoves [⟨"main", "left"⟩, ⟨"main", "right"⟩])
  if (noMoves []).isOk then throw (IO.userError "empty run without exclusions passed")
  let wrong := { first with operation := { first.operation with units := [99] } }
  let bad : Step := ⟨[wrong], []⟩
  let [remaining] ← IO.ofExcept (Resolved.steps input [chunk] [] [⟨"main", first.owner⟩]) |
    throw (IO.userError "expected one surviving step")
  match rejected : start.push bad with
  | .ok _ => throw (IO.userError "expected invalid ordinal to fail")
  | .error _ =>
    let failed := (SelectorCoverage.noneRefused start).record rejected
    match accepted : start.push remaining with
    | .error why => throw (IO.userError why.reason)
    | .ok kept =>
      unless kept.moves.map (·.owner) == [second.owner] do throw (IO.userError "wrong survivor")
      if (SelectorCoverage.check [checked] [] all kept (failed.advance accepted)).isOk then
        throw (IO.userError "refusal on a different selection excused a required owner")
  let (_, partialChunk, emptyReceipt) ← IO.ofExcept (resolve source #[direct])
  if (SelectorResolution.certify input modules partialChunk hits).isOk then
    throw (IO.userError "lost structural owner while retaining the direct pin")
  if (SelectorResolution.certify input modules partialChunk emptyReceipt).isOk then
    throw (IO.userError "lost structural owner and its resolver evidence")

/-- A valid graph which puts both residual rows in one file cannot satisfy
the interval request, even though every logical owner was published. -/
private def missingInterval : IO Unit := do
  let modules := #[member "body" "b" "b"]
  let (input, logical, receipt) ← IO.ofExcept (resolve
    "export const a = 7; export const b = 7; export const c = 7;" modules (.catchallIntervals "rest"))
  let chunk := { logical with intervalCatchall := some "rest" }
  let checked ← IO.ofExcept (SelectorResolution.certify input modules chunk receipt)
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let steps ← IO.ofExcept (Resolved.steps input [logical] [] [])
  let .ok (unsplit, _) := execute initial [] false steps | throw (IO.userError "unsplit control failed")
  let .error why := SelectorCoverage.check [checked] [] unsplit.moves unsplit (SelectorCoverage.noneRefused unsplit)
    | throw (IO.userError "one catchall file covered two separate intervals")
  unless why == "required selector owner not attempted" do throw (IO.userError why)

private def controls : IO Unit := do
  let (input, chunk, _) ← IO.ofExcept (resolve "const a = 7; const b = 7; export const result = a + b;"
    #[member "left" "a" "a", member "right" "b" "b"])
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [] [])
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let (batch, _) ← IO.ofExcept ((execute initial [] false steps).mapError (·.refusal.reason))
  let ops := operations false steps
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
  if (check [chunk] batch.moves (operations false steps.reverse) batch.state).isOk then
    throw (IO.userError "batch assembly reordered the accepted owners")
  -- Only the first owner requests a nonexistent provider. Retry must
  -- rebuild the chunk's import list without that owner.
  let retry := { chunk with placement := { chunk.placement with imports := [("left", [.module "missing"])] } }
  let attempts ← IO.ofExcept (Resolved.steps input [retry] [] [])
  if (execute initial [] false attempts).isOk then
    throw (IO.userError "missing provider should refuse the batch")
  let attempt (step : Step) :
      StateT (Selection initial [] true) (Except String) (Option Refusal) := do
    match (← get).push step with
    | .error why => return some why
    | .ok next => set next; return none
  let ((), kept) ← IO.ofExcept ((convert input [retry] [] [] attempt).run (empty initial []))
  unless kept.moves.map (·.owner) == ["right"] do
    throw (IO.userError "retry retained the wrong owners")
  let retained := operations true kept.steps.toList
  let _ ← IO.ofExcept (check [retry] kept.moves retained kept.state)
  if (check [retry] batch.moves ops kept.state).isOk then
    throw (IO.userError "refused batch took credit for the retry")

open CoreJS CoreJS.LinkedBehavior

/-- Read the printed and restored modules, including their generated export
names. A different graph with its own valid startup and syntax must still
answer to the original resolver rows before the directory is promoted. -/
private def physical (root : System.FilePath) (expected chosen : ChunkPlacement)
    (input : GraphInput) (label : String) (shouldPass : Bool) : IO Unit := do
  let steps ← IO.ofExcept (Resolved.steps input [chosen] [] [])
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let (run, _) ← IO.ofExcept ((execute initial [] false steps).mapError (·.refusal.reason))
  let edits := renames run.moves
  let facts (file : GraphModule) := RenameFacts.ofNodes file.nodes
  let names ← IO.ofExcept ((edits.foldlM Names.push (unchanged run.state facts (renameClaims edits))).mapError
    (·.reason))
  let state := names.state
  let [part] := state.checked.parts | throw (IO.userError "expected one source")
  unless names.kept.size == 2 && steps.length == 2 do
    throw (IO.userError "expected two renamed exports from two batched steps")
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
      let ops := operations false steps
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
  let moves := (← IO.ofExcept (Resolved.steps input [alias] [] [])).flatMap (·.moves)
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

end EsmSplit.Approaches.Operations

namespace EsmSplit.Approaches.Operations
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
  let .error fromResolver := SelectorResolution.resolveWithHelpers files entry spec |
    throw (IO.userError "missing selector resolved")
  let .error fromOrigins := SelectorResolution.certifyWithOriginsDetailed files entry spec |
    throw (IO.userError "missing selector certified")
  let some diagnostics := fromOrigins.selectorFailure | throw (IO.userError "missing selector diagnostics")
  unless fromResolver.reason == fromOrigins.reason && fromResolver.selectorFailure == some diagnostics &&
      diagnostics.compress.contains "no_match" do throw (IO.userError "lost original no-match outcome")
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
  let one : SelectorCandidates.ModuleSpec → IO (Bool × List ChunkPlacement × List Move) := fun choice => do
    let spec : SelectorCandidates.ChunkProgram := {
      chunk := "main", program := parsed.program, modules := #[choice, decoy], mode := .inlineInEntry
      sourceSha256 := some digest, importOrder := #["owner", "other"] }
    let result ← IO.ofExcept (SelectorResolution.certifyWithOrigins files entry spec)
    let h : NamedSlices.Slice := ⟨"owner", "owner-part-0", [0]⟩
    let d : NamedSlices.Slice := ⟨"other", "other", [1]⟩
    let f : NamedSlices.Slice := ⟨"owner", "owner", [2]⟩
    let check := NamedSlices.check result ["owner"]
    unless (check [h,d,f]).isOk == (choice.spec.members.size == 1) do
      throw (IO.userError "helper split disagrees with the original explicit pin")
    for bad in [[d,f], [h,d,{f with units := [0,2]}], [h,{d with units := [2]},{f with units := [1]}],
        [{h with physicalOwner := d.physicalOwner},d,f], [{h with physicalOwner := "owner-part-2"},d,f]] do
      if (check bad).isOk then throw (IO.userError "accepted a missing, duplicate, or redirected helper")
    let chunks := [result.checked.chunk]
    let moves := (← IO.ofExcept (Resolved.steps files chunks [] [])).flatMap (·.moves)
    return ((check [h,d,f]).isOk, chunks, moves)
  let (inferred, c1, m1) ← one inferH
  let (explicitPin, c2, m2) ← one pinH
  unless inferred && !explicitPin do throw (IO.userError "wrong helper-only authorization")
  if (c1,m1) = (c2,m2) then
    let a ← IO.ofExcept (requested c1 m1)
    let b ← IO.ofExcept (requested c2 m2)
    unless a == b && a.any (fun row => row.target == moduleTarget entry "main" "owner" && row.units == [0,2]) do
      throw (IO.userError "requested did not return exact shared owner ordinals")
  else throw (IO.userError "complete requested arguments distinguish these specs")

end EsmSplit.Approaches.Operations

public def main : IO Unit := do
  EsmSplit.Approaches.Operations.checkOriginDiagnostics
  EsmSplit.Approaches.Operations.explicitOrInferred
  EsmSplit.Approaches.Operations.unclaimedWitness
  EsmSplit.Approaches.Operations.structuralWitness
  EsmSplit.Approaches.Operations.anonymousWitness
  EsmSplit.Approaches.Operations.omissions
  EsmSplit.Approaches.Operations.controls
  EsmSplit.Approaches.Operations.missingInterval
  EsmSplit.Approaches.Operations.renamedOwners
  EsmSplit.Approaches.Operations.nested
