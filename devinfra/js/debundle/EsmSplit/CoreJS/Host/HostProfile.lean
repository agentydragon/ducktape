module

public import EsmSplit.CoreJS.Runtime.Host.Interaction

@[expose] public section

namespace CoreJS

/-- How lowering resolves a global name. The world supplies what a read or `typeof` observes. -/
inductive HostProfile where
  /-- A fresh realm with selected writable ECMAScript bindings. No Window
  aliases or promises of stable ambient reads are implied. -/
  | standaloneECMAScript
  /-- Lower any mutable ambient binding as a read from the world. -/
  | openWorldReferences
  deriving DecidableEq, Repr

namespace HostProfile

def label : HostProfile → String
  | .standaloneECMAScript => "standalone-ecmascript"
  | .openWorldReferences => "open-world-references"

/-- These names have installed, writable data properties in the spec heap.
Keep Object on the ambient path until Object.prototype.constructor
and the global binding resolve to the same constructor identity. -/
def ordinaryBuiltins : List String := ["Array", "String", "Math"]

def writableGlobal (profile : HostProfile) (name : String) : Bool :=
  profile == .standaloneECMAScript &&
    (ordinaryBuiltins.contains name || (IntegerViewKind.ofName? name).isSome)

/-- Lower the ambient identifier's `typeof` to a world observation. The three immutable ECMAScript bindings keep
their literal lowering. -/
def observesAmbient (profile : HostProfile) (name : String) : Bool :=
  !profile.writableGlobal name && !["undefined", "Infinity", "NaN"].contains name

end HostProfile

end CoreJS

end
