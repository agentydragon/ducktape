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
  { base with
    hostObject := tagged.hostObject
    hostRef := if o.inheritedCall then (NativeSource.withToStringCall base).hostRef else base.hostRef }

def NodeObservations.world (o : NodeObservations) (base : World) : World :=
  NativeSource.world (o.install base) o.sources

/-- The isolated VM uses its own native observations and compilation
permission. Reference startup still requires both ambient promises. -/
def nodeVmWorld (ps : List HostPromise) (o : NodeObservations) : World :=
  o.world (referenceWorld ps none true)

end EsmSplit.Approaches.Operations

end
