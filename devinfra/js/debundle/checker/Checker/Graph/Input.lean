module

public import Checker.Graph.Identity
public import Checker.Graph.Module
public import Checker.LiteralWriterRoute
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.StandIn
public import EsmSplit.ESTree.StandInSummary
public import NativeJs.Input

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
  /-- The uses of `import.meta` that the host promises make the same in every module (`HostPromise.sharedMeta`),
  and `import()` of the host modules; each module decodes with them if its own code cannot change them (`ModuleLocation.sealedMeta`). -/
  sharedMeta : List SharedMeta := []
  staticResolve : Bool := false
  /-- The absolute URL path the entry's directory is served at, before and after the change. -/
  baseUrl : Option String := none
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

/-- Lower `file` with units numbered from `base`. Only the settings of `input` matter, not its files. -/
def GraphInput.decode (input : GraphInput) (base : GraphUnitId) (file : GraphModule) :
    Except String (Module × List LinkedInput.TemplateSite) :=
  (LinkedInput.decodeOperationsModule file.name file.nodes base.toNat
    input.sharedMeta input.staticResolve input.profile).mapError fun why => s!"{file.name}: {why}"

def GraphInput.add (input : GraphInput) (file : GraphModule) (decoded : Module × List LinkedInput.TemplateSite) :
    GraphInput :=
  { input with
    files := input.files.push (file, decoded),
    nextUnit := input.nextUnit.advance file.nodes.size }

def GraphInput.push (input : GraphInput) (file : GraphModule) : Except String GraphInput :=
  return input.add file (← input.decode input.nextUnit file)

/-- Push each file in turn. Their numbers follow from their sizes, so they are lowered side by side. -/
def GraphInput.pushAll (input : GraphInput) (files : Array GraphModule) : Except String GraphInput := do
  let settings := { input with files := #[] }
  let (lowering, _) := files.foldl (init := (#[], input.nextUnit)) fun (tasks, base) file =>
    (tasks.push (file, Task.spawn fun _ => settings.decode base file), base.advance file.nodes.size)
  lowering.foldlM (init := input) fun input (file, decoded) => return input.add file (← decoded.get)

/-- JavaScript standing for the host module `name`, which has no source here. Its loop is one opaque unit that declares a
cell for each of the `exports` the graph imports and one for its namespace. The world runs that unit where the module
would evaluate, and any later unknown code can write the cells, as a host can through `syncBuiltinESMExports`. -/
def hostModuleSource (specifier : String) (exports : List String) : String :=
  let quote (s : String) := (Lean.Json.str s).compress
  let cells := (exports.filter (· != ModuleInput.namespaceExport)).zipIdx
  s!"do \{ var \{ {String.join (cells.map fun (x, i) => s!"{quote x}: export{i}, ")}namespace } = hostModule({quote specifier}); } while (false);\n" ++
    s!"export \{ {String.join (cells.map fun (x, i) => s!"export{i} as {quote x}, ")}namespace as {quote ModuleInput.namespaceExport} };\n"

/-- Add a host module after every file that imports from it. -/
def GraphInput.pushHostModule (input : GraphInput) (name : String) : Except String GraphInput := do
  let some specifier := ModuleInput.hostSpecifier? name | throw s!"{name} does not name a host module"
  let requested := input.files.toList.flatMap fun (_, original, _) =>
    (original.imports.filter (·.source == name)).flatMap (·.names.map Prod.fst)
  let parsed ← NativeJs.resolveSource (hostModuleSource specifier requested.eraseDups)
  let next ← input.push (← GraphModule.fromAST name parsed.program (some []))
  let some (_, original, _) := next.files.back? | throw s!"{name}: missing host module"
  unless original.body matches [(_, .opaque _ _ [] [] .world)] do
    throw s!"{name}: a host module must stay unknown code"
  return next

/-- An untouched module has either a single opaque placeholder or the actual source
nodes when its imported field helper and captured member lower selectively. -/
def GraphInput.pushStandIn (input : GraphInput) (name : String) (summary : ESTree.StandInSummary.Summary) :
    Except String (GraphInput × List String) := (do
  let source := summary.sourceText
  let original ← StandIn.ofSummary name summary input.nextUnit.toNat
  let mut deps := #[]
  for req in original.imports do
    checkDependency req.source
    deps := deps.push req.source
  let targets ← summary.dynamicImports.filterMapM fun request =>
    (reservedResource? input.baseUrl name request).mapError fun why => s!"dynamic import {request}: {why}"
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
