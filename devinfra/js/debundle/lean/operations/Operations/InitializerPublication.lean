import Operations.InitializerOutput
import Operations.InitializerPlan
import EsmSplit.CoreJS.InitializerChain
import EsmSplit.ESTree.InitializerModules
import EsmSplit.ModulePath
import NativeJs.Input

namespace EsmSplit.Approaches.Operations.InitializerPublication

/-- Find the physical declaration that produced the selected executable slot. A
split declarator shares its statement span with its siblings. Pass the whole
physical statement to the renderer, which requires exactly one declarator. -/
private def sourceIndex (prior : InitializerOutput.ReadbackContext) (request : InitializerPlan.Request)
    (stock : ESTree.Program) : Except String Nat := do
  let some part := prior.state.parts.find? (·.file.name == request.source) | throw "initializer chunk is absent"
  let some caller := prior.physical.find request.source | throw "initializer caller is absent"
  let id := (GraphUnitId.forOrdinal part.base request.ordinal).toNat
  let some index := caller.body.findIdx? (·.1 == id) | throw "initializer declaration moved out of its source"
  let units ← ESTreeUnits.nodes stock
  let slots := CoreJS.LinkedInput.executableSlots units
  unless slots.size == caller.body.length do throw "initializer caller executable slot count differs"
  let some span := slots[index]?.bind (fun slot => units[slot]?.bind (·.span)) |
    throw "missing staged initializer range"
  let some physical := stock.body.findIdx? (·.span == some span) | throw "missing physical initializer declaration"
  return physical

private structure Site where
  request : InitializerPlan.Request
  privateRow : Nat

/-- The sites are stored in the order in which the proof erases their rows. -/
private structure Progress (state : GraphState) where
  context : InitializerOutput.ReadbackContext
  sites : List Site
  proof : CoreJS.InitializerCallBody.InitializerChain state.layout.strength
    (CoreJS.HostPromise.Worlds state.promises) state.installed context.installed (sites.map Site.privateRow)
  originalNames : context.originalModules = state.before.modules.map CoreJS.Module.name
  exports : PreservesPublicExports state.before.modules state.installed context.installed

/-- Follow the public binding cells from the input through the intermediate
link authenticated by this readback. -/
private theorem extendExports {state : GraphState} (prior : Progress state)
    (out : InitializerOutput.CheckedOutput prior.context) :
    PreservesPublicExports state.before.modules state.installed out.next.installed := by
  intro w display before after original member cells resolved
  let middle := out.beforeLink.forWorld w display
  obtain ⟨intermediate, atMiddle, first⟩ := prior.exports before middle original member cells resolved
  have named : original.name ∈ prior.context.originalModules := by
    rw [prior.originalNames]
    exact List.mem_map.mpr ⟨original, member, rfl⟩
  obtain ⟨other, published, atMiddle', atEnd, last⟩ := out.proof.originalExports middle after original.name named
  have same : intermediate = other := Except.ok.inj (atMiddle.symm.trans atMiddle')
  subst other
  exact ⟨published, atEnd, first.trans last⟩

private def Site.toJson (site : Site) (guarantee : String) : Lean.Json :=
  let request := site.request
  Lean.Json.mkObj [("source", .str request.source), ("unit", Lean.toJson request.ordinal.toNat),
    ("target", .str request.target), ("binding", .str request.binding), ("helper", .str request.helper),
    ("privateRow", Lean.toJson site.privateRow), ("guarantee", .str guarantee)]

private def applySite (state : GraphState) (stage : System.FilePath)
    (progress : Progress state) (request : InitializerPlan.Request) : IO (Progress state) := do
  if progress.sites.any (fun site =>
      site.request.source == request.source && site.request.ordinal == request.ordinal) then
    throw (IO.userError s!"duplicate initializer site {request.source} at unit {request.ordinal.toNat}")
  let callerFile := stage / request.source
  let providerFile := stage / request.target
  let callerText ← IO.FS.readFile callerFile
  let providerText ← IO.FS.readFile providerFile
  let caller ← IO.ofExcept (NativeJs.resolveSource callerText)
  let provider ← IO.ofExcept (NativeJs.resolveSource providerText)
  let index ← IO.ofExcept (sourceIndex progress.context request caller.program)
  let specifier := EsmSplit.relativeUrlSpecifier request.source request.target
  let (newCaller, newProvider) ← IO.ofExcept
    (ESTree.InitializerSource.renderModules callerText providerText specifier request.helper caller index)
  IO.FS.writeFile callerFile newCaller
  IO.FS.writeFile providerFile newProvider
  let callerRead ← NativeJs.readModule callerFile
  let providerRead ← NativeJs.readModule providerFile
  IO.ofExcept do
    ESTree.InitializerSource.checkModules callerText newProvider specifier request.helper index
      caller provider callerRead providerRead
    let out ← InitializerOutput.check progress.context request.source request.target request.ordinal request.helper callerRead providerRead
    let site : Site := { request, privateRow := out.helperId.toNat + 1 }
    return ⟨out.next, site :: progress.sites, progress.proof.add out.proof,
      out.namesStable.trans progress.originalNames, extendExports progress out⟩

/-- Reparse each staged edit before applying the next. A failed edit leaves the
entire directory unpublished. Report sites in the order the caller supplied. -/
def apply (state : GraphState) (stage : System.FilePath) (requests : List InitializerPlan.Request) :
    IO (List (String × Lean.Json)) := do
  let initial : Progress state := ⟨.ofGraph state, [], .ofLayout state.layout.holds, rfl, state.layout.publicExports⟩
  let final ← requests.foldlM (applySite state stage) initial
  let strength := state.layout.strength.label
  match final.sites.reverse with
  | [] => return []
  | [site] => return [("initializer", site.toJson ("private-row-projected/" ++ strength))]
  | sites =>
    let guarantee := "private-rows-projected/" ++ strength
    return [("initializers", .arr (sites.map (·.toJson guarantee)).toArray), ("guarantee", .str guarantee)]

end EsmSplit.Approaches.Operations.InitializerPublication
