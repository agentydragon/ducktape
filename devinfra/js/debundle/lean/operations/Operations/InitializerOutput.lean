module

public import Operations.Graph
public import Operations.Rename
public import EsmSplit.CoreJS.ConstructedOutput
public import EsmSplit.CoreJS.LinkedInitializer
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.SyntaxMatch
public import EsmSplit.ESTreeUnits
public import NativeJs.Resolve

public section


/-! Authenticate the two reread modules of each terminal initializer extraction
against the preceding checked layout. The caller authenticates the two changed
source forms before using this linked check. -/

namespace EsmSplit.Approaches.Operations.InitializerOutput

open CoreJS

/-- The current modules and syntax, starting from a checked graph and updated
only after an initializer passes the linked readback check. -/
structure ReadbackContext where
  private mk ::
  state : GraphState
  /-- The module bodies and imports represented in the emitted files. -/
  physical : CoreJS.Program
  /-- The linked program includes the model's template registry. -/
  installed : CoreJS.Program
  /-- Names of the modules whose public exports the graph checker authenticates. -/
  originalModules : List String
  /-- The canonical syntax by unit ID, including earlier calls and helpers. -/
  canonicalUnits : LinkedInput.OriginalUnits

def ReadbackContext.ofGraph (state : GraphState) : ReadbackContext :=
  { state
    physical := ⟨state.entry, state.parts.toList.flatMap (·.modules)⟩
    installed := state.layout.installed
    originalModules := state.before.modules.map (·.name)
    canonicalUnits := { nodes := state.nodes
                        paths := state.parts.flatMap fun (part : GraphPart) => part.file.nodes.map fun _ => part.file.name } }

/-- The reconstructed layout and its projected guarantee against the exact
incoming layout. -/
structure CheckedOutput (prior : ReadbackContext) where
  private mk ::
  next : ReadbackContext
  helperId : GraphUnitId
  /-- Reuse the source side of this exact linked check when composing export evidence. -/
  beforeLink : CoreJS.LinkedBehavior.CheckedLink prior.installed CoreJS.World.probe []
  namesStable : next.originalModules = prior.originalModules
  proof : InitializerCallBody.CheckedInitializer prior.installed next.installed
    prior.originalModules (helperId.toNat + 1)

private def owner (state : GraphState) (name : String) : Except String GraphPart := do
  let some part := state.parts.toList.find? (·.modules.any (·.name == name)) |
    throw s!"initializer output has no checked module {name}"
  if part.standIn then throw s!"{name}: initializer output cannot alter a stand-in"
  return part

private def currentModule (context : ReadbackContext) (name : String) : Except String CoreJS.Module := do
  let some m := context.physical.find name | throw s!"missing checked module {name}"
  return m

private def spareUnit (context : ReadbackContext) : Except String GraphUnitId := do
  let installed := context.installed
  let used := Std.HashSet.ofList (installed.modules.flatMap (·.body.map Prod.fst))
  let regions := installed.regions
  for part in context.state.parts do
    unless part.standIn do
      for (node, i) in part.file.nodes.zipIdx do
        if node.item matches .import_ _ | .exportNamed { declaration := none, source := none, .. } then
          let id := GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat i)
          if id.toNat < regions && !used.contains id.toNat then return id
  throw "the checked layout has no unused import or export ordinal in its allocated regions"

private def restoredNodes (part : GraphPart) (name : String) (read : NativeJs.ResolvedProgram) :
    Except String (Array ESTree.TopLevel) :=
  ESTreeUnits.nodes (restoreProgram part.renames.restore
    (fun worker => worker != part.file.name && part.modules.any (·.name == worker)) name read.program)

private def declares (helper : String) (node : ESTree.TopLevel) : Bool :=
  (ESTreeUnits.declarators node).any fun row =>
    match row.id with
    | .identifier name => name.name == helper
    | _ => false

private def unchangedBody (name : String) (exceptId : Nat) (before after : CoreJS.Module) :
    Except String Unit := do
  let old := before.body.filter (·.1 != exceptId)
  let new := after.body.filter (·.1 != exceptId)
  unless old.length == new.length do throw s!"{name}: initializer changed the executable layout"
  for ((id, expected), (actualId, actual)) in old.zip new do
    unless id == actualId && (SyntaxMatch.stmtEq actual expected).isSome do
      throw s!"{name}: initializer changed existing unit {id}"

private def callerImportsMatch (provider helper : String) (before after : List Import) : Bool := Id.run do
  let binding := (helper, helper)
  let mut count := 0
  let mut erased := #[]
  let mut withoutExtraRequest := #[]
  for request in after do
    if request.source == provider then
      let names := request.names.filter (· != binding)
      count := count + (request.names.length - names.length)
      let restored := { request with names }
      erased := erased.push restored
      if request.names != [binding] then withoutExtraRequest := withoutExtraRequest.push restored
    else
      erased := erased.push request
      withoutExtraRequest := withoutExtraRequest.push request
  return count == 1 && (erased.toList == before || withoutExtraRequest.toList == before)

private def lower (state : GraphState) (part : GraphPart) (name : String) (nodes : Array ESTree.TopLevel)
    (ids : List Nat) (original : LinkedInput.OriginalUnits) : Except String CoreJS.Module :=
  LinkedInput.parseLinkedModuleWithOrdinals name nodes ids .openWorldReferences (some original)
    (pinned := name == part.file.name) (absentKeys := HostPromise.importMetaAbsentKeys state.promises)
    (emptyMap := part.emptyMap)

/-- Validate the retained source identities and glue, then check the two actual
linked schedules. The resulting context retains the accepted readback for the
next extraction. -/
def check (prior : ReadbackContext) (caller provider : String) (site : FileUnitOrdinal) (helper : String)
    (callerRead providerRead : NativeJs.ResolvedProgram) : Except String (CheckedOutput prior) := do
  unless caller != provider do throw "initializer caller and provider must be distinct modules"
  let callerPart ← owner prior.state caller
  let providerPart ← owner prior.state provider
  if prior.originalModules.contains provider then throw s!"{provider}: initializer provider must be generated"
  let callerBefore ← currentModule prior caller
  let providerBefore ← currentModule prior provider
  ConstructedOutput.checkNoWrittenImports
    ((∅ : Std.TreeMap String (List String)).insert caller callerRead.writtenImports.toList
      |>.insert provider providerRead.writtenImports.toList)
  let siteId := (GraphUnitId.forOrdinal callerPart.base site).toNat
  let some siteIndex := callerBefore.body.findIdx? (·.1 == siteId) |
    throw s!"{caller}: original initializer ordinal {site.toNat} is not in the checked module"
  let helperId ← spareUnit prior
  let callerNodes ← restoredNodes callerPart caller callerRead
  let providerNodes ← restoredNodes providerPart provider providerRead
  let callerSlots := LinkedInput.executableSlots callerNodes
  let providerSlots := LinkedInput.executableSlots providerNodes
  unless callerSlots.size == callerBefore.body.length do
    throw s!"{caller}: initializer changed the number of caller units"
  unless providerSlots.size == providerBefore.body.length + 1 do
    throw s!"{provider}: expected exactly one additional executable unit"
  let some siteNode := callerSlots[siteIndex]?.bind (callerNodes[·]?) |
    throw s!"{caller}: missing reread initializer site"
  let [(helperSlot, helperIndex)] :=
    providerSlots.toList.zipIdx.filter fun (slot, _) =>
      (providerNodes[slot]?).any (declares helper) |
    throw s!"{provider}: expected one declaration of initializer helper {helper}"
  let some helperNode := providerNodes[helperSlot]? |
    throw s!"{provider}: missing reread initializer helper"

  -- Only these two nodes have new syntax, checked by the source renderer.
  -- The parser authenticates the retained opaque syntax against every other
  -- accepted slot and uses the same IDs for all existing linked units.
  let canonicalUnits : LinkedInput.OriginalUnits :=
    { nodes := (prior.canonicalUnits.nodes.set! siteId siteNode).set! helperId.toNat helperNode
      paths := (prior.canonicalUnits.paths.set! siteId caller).set! helperId.toNat provider }
  let providerIds := providerBefore.body.map Prod.fst
  let providerIds := providerIds.take helperIndex ++ (helperId.toNat :: providerIds.drop helperIndex)
  let callerAfter ← lower prior.state callerPart caller callerNodes (callerBefore.body.map Prod.fst) canonicalUnits
  let providerAfter ← lower prior.state providerPart provider providerNodes providerIds canonicalUnits
  unchangedBody caller siteId callerBefore callerAfter
  unchangedBody provider helperId.toNat providerBefore providerAfter

  unless callerAfter.exports == callerBefore.exports do
    throw s!"{caller}: initializer changed caller exports"
  unless callerImportsMatch provider helper callerBefore.imports callerAfter.imports do
    throw s!"{caller}: expected the helper import and unchanged existing requests"
  unless providerAfter.imports == providerBefore.imports do
    throw s!"{provider}: initializer changed provider imports"
  let pair := (helper, helper)
  unless providerAfter.exports.countP (· == pair) == 1 &&
      providerAfter.exports.filter (· != pair) == providerBefore.exports do
    throw s!"{provider}: expected one helper export and unchanged existing exports"
  let some (_, .decl _ _ (.call (.var callee) [])) := callerAfter.body.find? (·.1 == siteId) |
    throw s!"{caller}: reread initializer must call the helper with no arguments"
  unless callee == helper do throw s!"{caller}: initializer calls a different binding"
  let some (_, .decl .const binding _) := providerAfter.body.find? (·.1 == helperId.toNat) |
    throw s!"{provider}: initializer helper must be a const declaration"
  unless binding == helper do throw s!"{provider}: initializer declared a different binding"

  -- The template registry is model-only. Preserve it, its request order, and
  -- all untouched modules, including stand-ins, from the authenticated layout.
  let replace (old fresh : CoreJS.Module) : CoreJS.Module :=
    { fresh with imports := old.imports.filter (·.source == templateProviderName) ++ fresh.imports }
  let update (program : CoreJS.Program) : CoreJS.Program :=
    { program with modules := program.modules.map fun m =>
        if m.name == caller then replace m callerAfter
        else if m.name == provider then replace m providerAfter
        else m }
  let next := { prior with physical := update prior.physical, installed := update prior.installed, canonicalUnits }
  let linked ← LinkedBehavior.checkProbePair prior.installed next.installed
  let some ⟨proof⟩ :=
    InitializerCallBody.checkLinkedInitializer? linked prior.originalModules helperId.toNat siteId |
    throw "the linked initializer does not preserve the checked layout"
  return { next, helperId, beforeLink := linked.before, namesStable := rfl, proof }

end EsmSplit.Approaches.Operations.InitializerOutput

end
