module

public import Checker.Reference
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.NativeSource

@[expose] public section

namespace Debundle.Checker

open CoreJS

structure MethodTag where
  own : Bool
  ordinaryCallable : Bool

structure NodeObservations where
  weakMapTag : Bool
  tags : List (NativeSource.Receiver × MethodTag)
  inheritedCall : Bool
  weakMapToString : Bool
  extraSources : List NativeSource.Receiver

def NodeObservations.sources (o : NodeObservations) : List NativeSource.Receiver :=
  .hasOwnProperty :: o.extraSources

def installTags (base : World) (tags : List (NativeSource.Receiver × MethodTag)) : World :=
  tags.foldl (fun w (r, tag) =>
    NativeSource.withFunctionTag w r.identity tag.own tag.ordinaryCallable) base

/-- Tag and inherited method observations refine independent operations on the
same host state. No tag observation authorizes a source or a method lookup. -/
def NodeObservations.install (o : NodeObservations) (base : World) : World :=
  let tagged := if o.weakMapTag then NativeSource.withWeakMapTag base o.weakMapToString else base
  let tagged := installTags tagged o.tags
  { base with
    hostObject := tagged.hostObject
    hostRef := if o.inheritedCall then (NativeSource.withToStringCall base).hostRef else base.hostRef }

def NodeObservations.world (o : NodeObservations) (base : World) : World :=
  NativeSource.world (o.install base) o.sources

/-- The isolated VM uses its own native observations and compilation
permission. -/
def nodeVmWorld (ps : List HostPromise) (o : NodeObservations) : World :=
  o.world (referenceWorld ps none true)

end Debundle.Checker

end
