module

public import CoreJS.Syntax.Basic
public import CoreJS.Runtime.HostCall.Properties
public import CoreJS.Runtime.ECMAScript.Object.Prototype

@[expose] public section

namespace CoreJS

/-- The global binding spelling and the identity its lookup must return. See
[ResolveBinding](https://tc39.es/ecma262/#sec-resolvebinding). -/
structure IntrinsicBinding where
  name : String
  identity : IntrinsicIdentity
  deriving DecidableEq

/-- The key and value required of a read on that receiver. A general property read may
invoke an accessor. See [OrdinaryGet](https://tc39.es/ecma262/#sec-ordinaryget). -/
structure IntrinsicDataProperty where
  key : String
  value : HostValue
  deriving DecidableEq

structure StableIntrinsic where
  id : String
  binding : IntrinsicBinding
  property : IntrinsicDataProperty
  deriving DecidableEq

namespace StableIntrinsic

/-- `Math.PI` read through the unreplaced global `Math`. The property value is
ECMAScript semantics (`intrinsicConstant?`); only the binding is a premise. In a
browser `window.Math` is this global, so no separate browser descriptor exists. -/
def standardMathPI : StableIntrinsic :=
  ⟨"unreplaced_Math", ⟨"Math", .ofPath "Math"⟩, ⟨"PI", mathPI⟩⟩

/-- The deployment explicitly promises both the Math binding and its writable method
([Math.min](https://tc39.es/ecma262/#sec-math.min)). -/
def mathMin : StableIntrinsic :=
  ⟨"native_math_min", ⟨"Math", .ofPath "Math"⟩, ⟨"min", .identity (.intrinsic (.member "Math" "min"))⟩⟩

/-- `Symbol.for` read through the unreplaced global `Symbol`. ECMAScript makes `%Symbol%.for` writable, so both reads
are premised; what a call of the intrinsic returns is ECMAScript semantics (`symbolFor`). -/
def unreplacedSymbol : StableIntrinsic :=
  ⟨"unreplaced_Symbol", ⟨"Symbol", .ofPath "Symbol"⟩, ⟨"for", .identity IntrinsicName.symbolFor⟩⟩

/-- The writable Object.freeze method and the ambient Object binding both
retain their intrinsic identities throughout initialization. -/
def objectFreeze : StableIntrinsic :=
  ⟨"native_object_freeze", ⟨"Object", .ofPath "Object"⟩, ⟨"freeze", .identity Object.freezeHandle⟩⟩

def objectDefineProperty : StableIntrinsic :=
  ⟨"Object.defineProperty", ⟨"Object", .ofPath "Object"⟩,
    ⟨"defineProperty", .identity Object.definePropertyHandle⟩⟩

def objectDefineProperties : StableIntrinsic :=
  ⟨"Object.defineProperties", ⟨"Object", .ofPath "Object"⟩,
    ⟨"defineProperties", .identity Object.definePropertiesHandle⟩⟩

/-- Whether the descriptor's property value follows from ECMAScript rather
than a host observation. -/
def constant (d : StableIntrinsic) : Bool :=
  !observedHostProperty (.intrinsic d.binding.identity) d.property.key && (.intrinsic d.binding.identity) != IntrinsicName.symbol &&
    intrinsicConstant? (.intrinsic d.binding.identity) d.property.key == some d.property.value

/-- A stable intrinsic promise covers the global binding and, for mutable or
host-observed properties, the property read. -/
def Satisfied (d : StableIntrinsic) (w : World) : Prop :=
  w.StableRead (.binding d.binding.name) (.identity (.intrinsic d.binding.identity)) ∧
    (d.constant = false → w.StableRead (.property (.intrinsic d.binding.identity) d.property.key) d.property.value)

abbrev Worlds (ds : List StableIntrinsic) (w : World) : Prop :=
  ∀ d ∈ ds, d.Satisfied w

def assumption (d : StableIntrinsic) : String :=
  let result :=
    match d.property.value with
    | .identity name => s!"the stable host reference {name}"
    | .number bits => s!"the Number with binary64 bits {bits.toNat}"
    | .undef => "undefined"
  if d.constant then
    s!"{d.id}: Throughout initialization, reading the global binding {d.binding.name} returns the unreplaced intrinsic {d.binding.identity.handle} and has no observable effects. ({d.binding.identity.handle}.{d.property.key} is {result} by ECMAScript, which CoreJS models, so it is not a premise.)"
  else
    s!"{d.id}: Throughout initialization, reading the ambient binding {d.binding.name} returns {d.binding.identity.handle}, and reading its own data property {d.property.key} returns {result}; both reads are stable and effect-free."

def readExpr (d : StableIntrinsic) : Expr :=
  .get (.prim (.globalRef d.binding.name) []) (.str d.property.key)

end StableIntrinsic

end CoreJS

end
