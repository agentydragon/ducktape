module

public import Operations.Reference
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.NativeSource

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS

structure MethodTag where
  own : Bool
  ordinaryCallable : Bool

structure NodeObservations where
  weakMapTag : Bool
  definePropertyTag : Option MethodTag
  createTag : Option MethodTag
  inheritedCall : Bool
  weakMapToString : Bool
  extraSources : List NativeSource.Receiver

def NodeObservations.sources (o : NodeObservations) : List NativeSource.Receiver :=
  .hasOwnProperty :: o.extraSources

/-- Tag and inherited method observations refine independent operations on the
same host state. No tag observation authorizes a source or a method lookup. -/
def NodeObservations.install (o : NodeObservations) (base : World) : World :=
  let tagged := if o.weakMapTag then NativeSource.withWeakMapTag base o.weakMapToString else base
  let tagged := if let some method := o.definePropertyTag then
      NativeSource.withFunctionTag tagged Object.definePropertyHandle method.own method.ordinaryCallable
    else tagged
  let tagged := if let some method := o.createTag then
      NativeSource.withFunctionTag tagged Object.createHandle method.own method.ordinaryCallable
    else tagged
  { base with
    hostObject := tagged.hostObject
    hostRef := if o.inheritedCall then (NativeSource.withToStringCall base).hostRef else base.hostRef }

def NodeObservations.world (o : NodeObservations) (base : World) : World :=
  NativeSource.world (o.install base) o.sources

/-- A stable ambient type does not supply a property read. In the isolated
VM, reject writes that could introduce an inherited binding, even if a
later deletion would restore the original observation. Retain the id of
the explicit promise that supplied the row. -/
def nodeVmTypeofGuards (ps : List HostPromise) : List (PropertyKey × String) :=
  ps.flatMap fun
    | .observations id facts => facts.typeofBindings.filterMap fun
      | (name, .undefined) => some (.str name, id)
      | _ => none
    | _ => []

/-- The isolated VM uses its own native observations and compilation
permission. Reference startup still requires both ambient promises. -/
def nodeVmBase (ps : List HostPromise) : World :=
  let base := referenceWorld ps none true
  { base with absentRootKeys := base.absentRootKeys ++ nodeVmTypeofGuards ps }

def nodeVmWorld (ps : List HostPromise) (o : NodeObservations) : World :=
  o.world (nodeVmBase ps)

end EsmSplit.Approaches.Operations

end
