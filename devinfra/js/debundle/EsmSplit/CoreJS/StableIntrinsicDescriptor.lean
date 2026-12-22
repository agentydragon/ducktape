module

public import EsmSplit.CoreJS.Host.HostProfile
public import EsmSplit.CoreJS.Syntax
public import EsmSplit.CoreJS.Runtime.Host.Properties
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype

@[expose] public section

namespace CoreJS

/-- A stable host reference outside the modeled realm tables returns its
observed value without calling the evaluator or changing state. -/
theorem World.StableRead.readObservedRef_eq_pure {w : World} {ref value} (h : w.StableRead ref value)
    (plain : modeledRealmAddr? value.val = none) : (readObservedRef ref : M w Val) = pure value.val := by
  have raw : (readHostRef ref : M w Val) = pure value.val := by
    funext s
    exact readHostRef_direct s (h s.world.state)
  have noFunction : (value.val == .host IntrinsicName.functionPrototypeToString) = false := by
    cases h : (value.val == .host IntrinsicName.functionPrototypeToString)
    · rfl
    · simp [modeledRealmAddr?, h] at plain
  have noInteger : integerViewRealmAddr? value.val = none := by
    cases h : integerViewRealmAddr? value.val with
    | none => rfl
    | some _ => simp [modeledRealmAddr?, h, noFunction, Option.orElse] at plain
  have noError : errorRealmAddr? value.val = none := by
    simpa [modeledRealmAddr?, noFunction, noInteger, Option.orElse] using plain
  simp only [readObservedRef, raw, pure_bind, noFunction, Bool.false_eq_true, ite_false, noInteger, noError, Option.elim, ite_self]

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
  ⟨"unreplaced-Math", ⟨"Math", .math⟩, ⟨"PI", mathPI⟩⟩

/-- The deployment explicitly promises both the Math binding and its writable method
([Math.min](https://tc39.es/ecma262/#sec-math.min)). -/
def mathMin : StableIntrinsic :=
  ⟨"native-math-min", ⟨"Math", .math⟩, ⟨"min", .identity IntrinsicIdentity.mathMin.handle⟩⟩

/-- `Symbol.for` read through the unreplaced global `Symbol`. ECMAScript makes `%Symbol%.for` writable, so both reads
are premised; what a call of the intrinsic returns is ECMAScript semantics (`symbolFor`). -/
def unreplacedSymbol : StableIntrinsic :=
  ⟨"unreplaced-Symbol", ⟨"Symbol", .symbol⟩, ⟨"for", .identity IntrinsicName.symbolFor⟩⟩

/-- The writable Object.freeze method and the ambient Object binding both
retain their intrinsic identities throughout initialization. -/
def objectFreeze : StableIntrinsic :=
  ⟨"native-object-freeze", ⟨"Object", .object⟩, ⟨"freeze", .identity Object.freezeHandle⟩⟩

def objectDefineProperty : StableIntrinsic :=
  ⟨"Object.defineProperty", ⟨"Object", .object⟩,
    ⟨"defineProperty", .identity Object.definePropertyHandle⟩⟩

def objectDefineProperties : StableIntrinsic :=
  ⟨"Object.defineProperties", ⟨"Object", .object⟩,
    ⟨"defineProperties", .identity Object.definePropertiesHandle⟩⟩

/-- Whether the descriptor's property value follows from ECMAScript rather
than a host observation. -/
def constant (d : StableIntrinsic) : Bool :=
  !observedHostProperty d.binding.identity.handle d.property.key && d.binding.identity.handle != IntrinsicName.symbol &&
    intrinsicConstant? d.binding.identity.handle d.property.key == some d.property.value

/-- A stable intrinsic promise covers the global binding and, for mutable or
host-observed properties, the property read. -/
def Satisfied (d : StableIntrinsic) (w : World) : Prop :=
  w.StableRead (.binding d.binding.name) (.identity d.binding.identity.handle) ∧
    (d.constant = false → w.StableRead (.property d.binding.identity.handle d.property.key) d.property.value)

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

/-- The ordinary property evaluator dispatches this descriptor to the world's
receiver/key observation or to an ECMAScript constant. -/
def dispatched (d : StableIntrinsic) : Bool :=
  observedHostProperty d.binding.identity.handle d.property.key || d.constant

theorem member_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true) (plain : modeledRealmAddr? d.property.value.val = none) :
    (hostMember d.binding.identity.handle d.property.key : M w Val) = pure d.property.value.val := by
  simp only [dispatched, Bool.or_eq_true] at route
  rcases route with observed | isConstant
  · have notConstant : d.constant = false := by simp [constant, observed]
    simp only [hostMember, observed, ↓reduceIte,
      (hw.2 notConstant).readObservedRef_eq_pure plain]
  · have parts := isConstant
    simp only [constant, Bool.and_eq_true, Bool.not_eq_true', bne_iff_ne, ne_eq,
      beq_iff_eq] at parts
    obtain ⟨⟨notObserved, notSymbol⟩, found⟩ := parts
    simp only [hostMember, notObserved, beq_iff_eq, notSymbol, found,
      Bool.false_eq_true, ↓reduceIte]

/-- Direct-read evidence also requires that neither returned host handle is
converted into a modeled realm object. -/
abbrev DirectRead (d : StableIntrinsic) : Prop :=
  d.dispatched = true ∧ modeledRealmAddr? (.host d.binding.identity.handle) = none ∧
    modeledRealmAddr? d.property.value.val = none

def directRead? (d : StableIntrinsic) : Option (PLift d.DirectRead) :=
  if h : d.DirectRead then some ⟨h⟩ else none

/-- Match the exact global-property read justified by this descriptor. -/
def readMatch (d : StableIntrinsic) : (e : Expr) → Option (PLift (e = d.readExpr))
  | .get (.prim (.globalRef name) []) (.str key) =>
    if h : name = d.binding.name ∧ key = d.property.key then
      some ⟨by rw [h.1, h.2]; rfl⟩
    else none
  | _ => none

/-- Select the first direct read in the caller's effective list. Keep the
membership and expression proofs with the exact descriptor selected. -/
def selectDirect? (entries : List StableIntrinsic) (e : Expr) :
    Option {d : StableIntrinsic // d ∈ entries ∧ e = d.readExpr ∧ d.DirectRead} :=
  entries.attach.findSome? fun ⟨entry, mem⟩ => do
    let ⟨same⟩ ← entry.readMatch e
    let ⟨direct⟩ ← entry.directRead?
    return ⟨entry, mem, same, direct⟩

/-- `binding.key(text)` with one string literal argument. -/
def registryExpr (d : StableIntrinsic) (text : JSString) : Expr :=
  .callMethod (.prim (.globalRef d.binding.name) []) (.str d.property.key) [.str text]

def registryMatch (d : StableIntrinsic) :
    (e : Expr) → Option ((text : JSString) ×' e = d.registryExpr text)
  | .callMethod (.prim (.globalRef name) []) (.str key) [.str text] =>
    if h : name = d.binding.name ∧ key = d.property.key then
      some ⟨text, by rw [h.1, h.2]; rfl⟩
    else none
  | _ => none

/-- Parse exactly the production contracts used by certification. The returned
premises are still enforced by the caller when selecting a proof strategy. -/
def readContract (j : Lean.Json) : Except String (HostProfile × List StableIntrinsic) := do
  let presets : List (HostProfile × StableIntrinsic) :=
    [(.ecmascript, .objectDefineProperty)]
  match
    presets.find?
      (fun (p, d) =>
        j ==
          Lean.Json.mkObj
            [("profile", Lean.toJson p.label), ("stableIntrinsicValues", Lean.toJson [d.id])]) with
  | some (p, d) =>
    return (p, [d])
  | none =>
    return (← HostProfile.read j, [])

end StableIntrinsic

end CoreJS

end
