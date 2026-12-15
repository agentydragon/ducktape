module

public import Std.Data.HashMap
public import EsmSplit.CoreJS.RealmLayout
public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Table

@[expose] public section

/-! The spec realm (`SpecRealm.objects`) as objects of region 0 of the initial heap. An intrinsic the hand-written
realm already has keeps its object and address (`aliases`). The others (`fresh`) follow the hand-written realm in
table order, as `Obj`s built from their rows. -/

namespace CoreJS.SpecRealm

/-- Intrinsics whose hand-written objects stand for them. -/
def aliases : List (Id × Addr) :=
  (IntegerViewKind.all.map fun k => (IntrinsicName.ofPath k.name, integerViewConstructor k)) ++
  (IntegerViewKind.all.map fun k => (IntrinsicName.ofPath s!"{k.name}.prototype", integerViewProto k)) ++
  [("%Object.prototype%", objectProto), ("%Function.prototype%", functionProto), ("%Array.prototype%", arrayProto),
    ("%AsyncFunction.prototype%", asyncFunctionProto), ("%Iterator.prototype%", iteratorProto),
    ("%GeneratorFunction.prototype.prototype%", generatorProto),
    ("%GeneratorFunction.prototype%", generatorFunctionProto), ("%AsyncIteratorPrototype%", asyncIteratorProto),
    ("%AsyncGeneratorFunction.prototype.prototype%", asyncGeneratorProto),
    ("%AsyncGeneratorFunction.prototype%", asyncGeneratorFunctionProto), ("%RegExp.prototype%", regexpProto),
    ("%ArrayIteratorPrototype%", arrayIteratorProto), ("%Promise.prototype%", promiseProto),
    ("%MapIteratorPrototype%", mapIteratorProto), ("%Function.prototype.toString%", functionToString),
    ("%TypedArray.prototype%", integerViewBase), ("%TypedArray%", integerViewBaseConstructor)] ++
  (regexpGetters.mapIdx fun i (key, _) => (s!"get %RegExp.prototype.{key}%", ⟨0, regexpProto.index + 1 + i⟩)) ++
  [("%Map.prototype%", collectionProto .map), ("%Set.prototype%", collectionProto .set),
    ("%WeakMap.prototype%", collectionProto .weakMap), ("%WeakSet.prototype%", collectionProto .weakSet)]

/-- The intrinsics without a hand-written object, in table order. -/
def fresh : List Object :=
  objects.filter fun o => (aliases.lookup o.id).isNone

/-- The first address after the hand-written realm (`builtins`). -/
def freshBase : Nat :=
  arrayIteratorProto.index + 1 + realmSlots.length

def addresses : Std.HashMap Id Addr :=
  let fresh := fresh.mapIdx fun i o => (o.id, (⟨0, freshBase + i⟩ : Addr))
  Std.HashMap.ofList (aliases ++ fresh)

/-- Hand-written constructor addresses that have pinned global binding rows. -/
def integerViewAddress? (id : Id) : Option Addr :=
  match id with
  | "%Uint8Array%" => some (integerViewConstructor .uint8)
  | "%Uint16Array%" => some (integerViewConstructor .uint16)
  | "%Int32Array%" => some (integerViewConstructor .int32)
  | "%Uint32Array%" => some (integerViewConstructor .uint32)
  | _ => none

-- For `panic!` on a broken alias.
instance : Inhabited Addr := ⟨objectProto⟩
instance : Inhabited WellKnownSymbol := ⟨.iterator⟩
instance : Inhabited Obj := ⟨{ proto := none, props := [] }⟩

/-- The extractor resolves every intrinsic a row names (`intrinsics/extract.mjs`), so a miss is a broken alias. -/
def addr (id : Id) : Addr :=
  match integerViewAddress? id with
  | some a => a
  | none =>
    match addresses.get? id with
    | some a => a
    | none => panic! s!"no address for intrinsic {id}"

/-- The handwritten table reserves each integer-view constructor under the
matching spec intrinsic name. -/
theorem integerViewConstructorAlias (kind : IntegerViewKind) :
    aliases.lookup (IntrinsicName.ofPath kind.name) = some (integerViewConstructor kind) := by
  cases kind <;> simp [aliases, regexpGetters, IntegerViewKind.all, IntegerViewKind.name,
    IntrinsicName.ofPath, List.lookup]

/-- The generated objects excluded from `fresh` cannot overwrite any reserved
integer-view constructor alias when the address table is built. -/
theorem freshExcludesIntegerViewConstructor (kind : IntegerViewKind) (o : Object)
    (h : o ∈ fresh) : o.id ≠ IntrinsicName.ofPath kind.name := by
  intro heq
  have hnone : (aliases.lookup o.id).isNone := by
    have hfilter : o ∈ objects ∧ (aliases.lookup o.id).isNone := by
      simpa only [fresh, List.mem_filter] using h
    exact hfilter.2
  rw [heq, integerViewConstructorAlias] at hnone
  simp at hnone

/-- The stable constructor view used by proof-heavy global initialization. The
independent table check lives in `SpecRealm/HeapTest.lean`. -/
theorem addr_integerViewConstructor (kind : IntegerViewKind) :
    addr (IntrinsicName.ofPath kind.name) = integerViewConstructor kind := by
  cases kind <;> simp [addr, integerViewAddress?, IntegerViewKind.name, IntrinsicName.ofPath]

def wellKnown (member : String) : WellKnownSymbol :=
  match WellKnownSymbol.ofSpecMember? member with
  | some sym => sym
  | none => panic! s!"no well-known symbol {member}"

def Key.toPropertyKey : Key → PropertyKey
  | .str s => .str s
  | .symbol member => .symbol (.wellKnown (wellKnown member))

def Value.toVal : Value → Val
  | .intrinsic id => .obj (addr id)
  | .string s => .str (s : JSString)
  | .number bits => .num (Float.ofBits bits)
  | .boolean b => .bool b
  | .undefined => .undef
  | .symbol member => .symbol (.wellKnown (wellKnown member))
  | .globalThis => .obj globalObject

def Property.toEntry : SpecRealm.Property → PropertyKey × CoreJS.Property
  | .data key value w e c => (key.toPropertyKey, CoreJS.Property.data value.toVal w e c)
  | .accessor key get set e c =>
    let fn := fun (f : Option Id) => f.elim Val.undef (.obj ∘ addr)
    (key.toPropertyKey, CoreJS.Property.accessor (fn get) (fn set) e c)

/-- Keep the runtime's established dispatch name for the modeled Array Iterator
method while its object identity remains the spec table's intrinsic address. -/
def dispatchIdentity : Id → Id
  | "%ArrayIteratorPrototype.next%" => "ArrayIterator.prototype.next"
  | id => id

/-- A built-in function's `"length"` and `"name"` come first, as CreateBuiltinFunction defines them. -/
def Object.toObj (o : Object) : Obj :=
  let props := o.properties.map Property.toEntry
  let base : Obj := { proto := o.proto.map addr, props, extensible := o.extensible }
  let fixed := fun (key : String) (value : Val) => ((key : PropertyKey), CoreJS.Property.data value false false false)
  match o.kind with
  | .ordinary => base
  | .function name length configurable =>
    { base with
      code := some (.host (dispatchIdentity o.id)),
      props := [((PropertyKey.str "length"), CoreJS.Property.data (.num (Float.ofNat length)) false false configurable),
        (PropertyKey.str "name", CoreJS.Property.data (.str (name : JSString)) false false configurable)] ++ props }
  | .string => { base with kind := .primitiveWrapper (.str ""), props := fixed "length" (.num 0) :: props }
  | .boolean b => { base with kind := .primitiveWrapper (.bool b) }
  | .number bits => { base with kind := .primitiveWrapper (.num (Float.ofBits bits)) }
  | .array | .immutablePrototype => panic! s!"{o.id} needs its hand-written object (`aliases`)"

/-- Materialize an aliased object from its spec row. Its address is still the
reserved alias address, and references in the row resolve through `addr`. -/
def materialize (id : Id) : Obj :=
  match objects.find? (·.id == id) with
  | some row => row.toObj
  | none => panic! s!"no spec object {id}"

/-- The objects at `freshBase` onward. -/
def freshObjects : Array Obj :=
  (fresh.map Object.toObj).toArray

/-- SetDefaultGlobalBindings on an object whose [[Prototype]] is %Object.prototype%. The prototype is
implementation-defined (§ 9.3.3); Node's and browsers' chains reach %Object.prototype%. -/
def globalObjectObj : Obj :=
  { proto := some objectProto, props := globalProperties.map Property.toEntry }

end CoreJS.SpecRealm

end
