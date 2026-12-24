module

public import Checker.Graph.Identity
public import Checker.Graph.Module
public import Checker.LiteralWriterRoute
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.StandIn
public import EsmSplit.ESTree.StandInSummary

@[expose] public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- Graph modules in reading order, each decoded at its offset in the
graph-wide identity space. Decoding a module as soon as it is read lets an
unsupported unit refuse before the rest of the graph is parsed. -/
structure GraphInput where
  files : Array (GraphModule × CoreJS.Module × List LinkedInput.TemplateSite) := #[]
  literalOrigin : Option LiteralWriterRoute.Origin := none
  /-- Next graph-wide identity available when another file is decoded. -/
  nextUnit : GraphUnitId := GraphUnitId.ofNat 0
  /-- Names of the files that use stand-ins. -/
  standIns : List String := []
  /-- `import()` and `import.meta` uses supplied by the stand-in summaries. -/
  standInUses : LocationUses := {}
  /-- The `import.meta` keys the host promises make absent (`HostPromise.importMetaAbsentKeys`); each module
  decodes with those its own code cannot add (`ModuleLocation.absentImportMetaKeys`). -/
  absentKeys : List String := []
  emptyMap : Bool := false
  staticResolve : Bool := false
  /-- Authored atomic placement may check the same source again with new import lists. -/
  repeatSelections : Bool := false
  /-- Shared by every concrete module and the staged output decoder. -/
  profile : HostProfile := .openWorldReferences

/-- Finish lowering after discovery. The original parsed module graph, rather
than a proposed placement, determines the common representation. -/
def GraphInput.finishLowering (input : GraphInput) (entry : String) : GraphInput := Id.run do
  unless input.standIns.isEmpty do return input
  let original : Program := ⟨entry, input.files.toList.map (·.2.1)⟩
  let some h := ConstWriterLowering.check? original | return input
  let modules := h.program
  let files := input.files.map fun (file, raw, sites) =>
    (file, (modules.find raw.name).getD raw, sites)
  return { input with files, literalOrigin := some ⟨original, h⟩ }

def GraphInput.push (input : GraphInput) (file : GraphModule) : Except String GraphInput := do
  if input.staticResolve then
    unless file.nodes.all (fun node => ModuleLocation.importMetaUrlSealed (.ofModuleItem node.item)) do
      throw s!"{file.name}: static URL resolution requires sealed import.meta.url reads"
  let (original, sites) ← (LinkedInput.decodeOperationsModule file.name file.nodes input.nextUnit.toNat
    input.absentKeys input.emptyMap input.staticResolve input.profile).mapError
    fun why => s!"{file.name}: {why}"
  return { input with
    files := input.files.push (file, original, sites),
    nextUnit := input.nextUnit.advance file.nodes.size }

/-- An untouched module has either a single opaque placeholder or the actual source
nodes when its imported field helper and captured member lower selectively. -/
def GraphInput.pushStandIn (input : GraphInput) (name : String) (summary : ESTree.StandInSummary.Summary) :
    Except String (GraphInput × List String) := (do
  let source := summary.sourceText
  let original ← StandIn.ofSummary name summary input.nextUnit.toNat
  let mut deps := #[]
  for req in original.imports do
    EsmSplit.validateModulePaths [req.source]
    unless req.source.endsWith ".mjs" || req.source.endsWith ".js" do
      throw s!"expected a local .mjs or .js dependency: {req.source}"
    deps := deps.push req.source
  let targets ← summary.dynamicImports.mapM fun request =>
    (dynamicResource name request).mapError fun why => s!"dynamic import {request}: {why}"
  let uses := input.standInUses
  let uses : LocationUses :=
    { dependent := uses.dependent || summary.dependent
      targets := uses.targets ++ targets }
  let detailed := do
    let program ← summary.helperProgram
    guard (program.sourceText == some source)
    let file ← (GraphModule.fromAST name program (some [])).toOption
    let modeled ← LinkedInput.decodeFieldHelperStandIn? original file.nodes input.nextUnit.toNat
    return (file, modeled)
  let (file, original) := detailed.getD <|
    (⟨name, { body := #[], sourceType := .module, sourceText := source }, source, #[default], none, none⟩, original)
  let next : GraphInput :=
    { input with
      files := input.files.push (file, original, []),
      nextUnit := input.nextUnit.advance file.nodes.size,
      standIns := input.standIns ++ [name], standInUses := uses }
  return (next, deps.toList)).mapError
  fun why => s!"{name}: {why}"

end Debundle.Checker

end
