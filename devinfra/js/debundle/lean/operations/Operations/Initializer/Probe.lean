module

public import Operations.Initializer.Readback
public import EsmSplit.CoreJS.Transformation.Initializer.LinkedInitializer

public section

namespace EsmSplit.Approaches.Operations.InitializerOutput

open CoreJS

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
    prior.originalModules (helperId.toNat + 1) 256

/-- Compare the linked exports and the bounded probe execution for this authenticated readback. -/
def checkProbe (prior : ReadbackContext) (caller provider : String) (site : FileUnitOrdinal) (helper : String)
    (callerRead providerRead : NativeJs.ResolvedProgram) : Except String (CheckedOutput prior) := do
  let out ← readback prior caller provider site helper callerRead providerRead
  let some ⟨proof⟩ := InitializerCallBody.checkLinkedInitializer? out.linked prior.originalModules
      out.helperId.toNat out.siteId | throw "the linked initializer does not preserve the checked layout"
  return ⟨out.next, out.helperId, out.linked.before, out.namesStable, proof⟩

end EsmSplit.Approaches.Operations.InitializerOutput

end
