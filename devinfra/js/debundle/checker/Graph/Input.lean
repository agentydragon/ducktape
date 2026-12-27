module

public import Checker.Graph.Identity
public import Checker.Graph.Module
public import CoreJS.Modules.LinkedInput
public import CoreJS.Opaque.StandIn
public import ESTree.StandInSummary
public import NativeJS.Input

@[expose] public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- One source file together with the lowerer's decoded module and template sites. -/
structure LoweredFile where
  source : GraphModule
  original : CoreJS.Module
  templateSites : List LinkedInput.TemplateSite

/-- Graph modules in reading order, each decoded at its offset in the
graph-wide identity space. Decoding a module as soon as it is read lets an
unsupported unit refuse before the rest of the graph is parsed. -/
structure GraphInput where
  files : Array LoweredFile := #[]
  /-- Next graph-wide identity available when another file is decoded. -/
  nextUnit : GraphUnitId := GraphUnitId.ofNat 0
  /-- Names of the files that use stand-ins. -/
  standIns : List String := []
  /-- `import()` and `import.meta` uses supplied by the stand-in summaries. -/
  standInUses : LocationUses := {}
  /-- The uses of `import.meta` that the host promises make the same in every module (`HostPromise.sharedMeta`),
  and `import()` of the host modules; each module decodes with them if its own code cannot change them (`ModuleLocation.ofModule`). -/
  sharedMeta : List SharedMeta := []
  staticResolve : Bool := false
  /-- The absolute URL path the entry's directory is served at, before and after the change. -/
  baseUrl : Option String := none
  /-- A decoded static or dynamic request was rewritten relative to the served root. -/
  usedBaseUrl : Bool := false
  /-- Authored atomic placement may check the same source again with new import lists. -/
  repeatSelections : Bool := false
  /-- Shared by every concrete module and the staged output decoder. -/
  profile : HostProfile := .openWorldReferences

/-- Lower `file` with units numbered from `base`. Only the settings of `input` matter, not its files. -/
def GraphInput.decode (input : GraphInput) (base : GraphUnitId) (file : GraphModule) :
    Except String LoweredFile := do
  let (original, templateSites) ← (LinkedInput.decodeOperationsModule file.name file.nodes base.toNat
    input.sharedMeta input.staticResolve input.profile).mapError fun why => s!"{file.name}: {why}"
  return { source := file, original, templateSites }

def GraphInput.add (input : GraphInput) (lowered : LoweredFile) : GraphInput :=
  { input with
    files := input.files.push lowered,
    nextUnit := input.nextUnit.advance lowered.source.nodes.size }

def GraphInput.push (input : GraphInput) (file : GraphModule) : Except String GraphInput :=
  return input.add (← input.decode input.nextUnit file)

/-- Push each file in turn. Their numbers follow from their sizes, so they are lowered side by side. -/
def GraphInput.pushAll (input : GraphInput) (files : Array GraphModule) : Except String GraphInput := do
  let settings := { input with files := #[] }
  let (lowering, _) := files.foldl (init := (#[], input.nextUnit)) fun (tasks, base) file =>
    (tasks.push (Task.spawn fun _ => settings.decode base file), base.advance file.nodes.size)
  lowering.foldlM (init := input) fun input decoded => return input.add (← decoded.get)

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
  let requested := input.files.toList.flatMap fun lowered =>
    (lowered.original.imports.filter (·.source == name)).flatMap (·.names.map Prod.fst)
  let parsed ← NativeJS.resolveSource (hostModuleSource specifier requested.eraseDups)
  let next ← input.push (← GraphModule.fromAST name parsed.program (some []))
  let some lowered := next.files.back? | throw s!"{name}: missing host module"
  let original := lowered.original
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
  let targets ← (summary.dynamicImports ++ summary.absoluteRequires).filterMapM fun request =>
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
      files := input.files.push { source := file, original, templateSites := [] },
      nextUnit := input.nextUnit.advance file.nodes.size,
      standIns := input.standIns ++ [name], standInUses := uses }
  return (next, deps.toList)).mapError
  fun why => s!"{name}: {why}"

end Debundle.Checker

end
