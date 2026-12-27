module

public import Std.Data.HashMap
public import CoreJS.State.RealmLayout
public import CoreJS.Runtime.ECMAScript.SpecRealm.Table

@[expose] public section

/-! The spec realm (`SpecRealm.objects`) as objects of region 0 of the initial heap. An intrinsic the hand-written
realm already has keeps its object and address (`aliases`). The others (`fresh`) follow the hand-written realm in
table order, as `Obj`s built from their rows. -/

namespace CoreJS.SpecRealm

/-- A generated table name paired with the address established by the checked table. -/
structure IntrinsicId where
  name : Id
  address : Addr
  deriving DecidableEq, Repr

def resolveId? (table : Std.HashMap Id Addr) (name : Id) : Option IntrinsicId :=
  (table.get? name).map fun address => ⟨name, address⟩

def Value.references : Value → List Id
  | .intrinsic id => [id]
  | _ => []

def Property.references : SpecRealm.Property → List Id
  | .data _ value .. => value.references
  | .accessor _ get set .. => get.toList ++ set.toList

def Object.references (object : Object) : List Id :=
  object.proto.toList ++ object.properties.flatMap Property.references

def resolveReferences (table : Std.HashMap Id Addr) (object : Object) : Except String (List IntrinsicId) :=
  object.references.mapM fun name =>
    match resolveId? table name with
    | some id => .ok id
    | none => .error s!"no address for intrinsic reference {name} in {object.id}"

/-- Intrinsics whose hand-written objects stand for them. -/
def aliases : List (Id × Addr) :=
  (IntegerViewKind.all.map fun k => (IntrinsicIdentity.pathHandle k.name, integerViewConstructor k)) ++
  (IntegerViewKind.all.map fun k => (IntrinsicIdentity.pathHandle s!"{k.name}.prototype", integerViewProto k)) ++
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

-- For `panic!` on a broken alias.
instance : Inhabited Addr := ⟨objectProto⟩
instance : Inhabited WellKnownSymbol := ⟨.iterator⟩
instance : Inhabited Obj := ⟨{ proto := none, props := [] }⟩

/-- The extractor resolves every intrinsic a row names (`intrinsics/extract.mjs`), so a miss is a broken alias. -/
def addr (id : Id) : Addr :=
  match aliases.lookup id with
  | some a => a
  | none =>
    match addresses.get? id with
    | some a => a
    | none => panic! s!"no address for intrinsic {id}"

/-- Primitive strings inherit from this realm slot even if the global String
binding changes. Make region zero explicit for the reachability frame.
`HeapMap.stringPrototype_addr` checks the link to the generated address. -/
def stringPrototype : Addr := ⟨0, (addr "%String.prototype%").index⟩

/-- The handwritten table reserves each integer-view constructor under the
matching spec intrinsic name. -/
theorem integerViewConstructorAlias (kind : IntegerViewKind) :
    aliases.lookup (IntrinsicIdentity.pathHandle kind.name) = some (integerViewConstructor kind) := by
  cases kind <;> simp [aliases, regexpGetters, IntegerViewKind.all, IntegerViewKind.name,
    IntrinsicIdentity.pathHandle, List.lookup]

/-- The generated objects excluded from `fresh` cannot overwrite any reserved
integer-view constructor alias when the address table is built. -/
theorem freshExcludesIntegerViewConstructor (kind : IntegerViewKind) (o : Object)
    (h : o ∈ fresh) : o.id ≠ IntrinsicIdentity.pathHandle kind.name := by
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
    addr (IntrinsicIdentity.pathHandle kind.name) = integerViewConstructor kind := by
  simp only [addr, integerViewConstructorAlias]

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

/-- A built-in function's `"length"` and `"name"` come first, as CreateBuiltinFunction defines them. -/
def Object.toObj (o : Object) : Obj :=
  let props := o.properties.map Property.toEntry
  let base : Obj := { proto := o.proto.map addr, props, extensible := o.extensible }
  let fixed := fun (key : String) (value : Val) => ((key : PropertyKey), CoreJS.Property.data value false false false)
  match o.kind with
  | .ordinary => base
  | .function name length configurable =>
    { base with
      code := some (.host (.intrinsic (.ofHandle o.id))),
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

/-- The own properties in the row of an aliased object, for its hand-written object. An intrinsic that has a
hand-written object too is a reference to it. Any other function or constructor is its opaque host identity, which
calls dispatch on. -/
def properties (id : Id) : List (PropertyKey × CoreJS.Property) :=
  let ref := fun id => match aliases.lookup id with | some a => Val.obj a | none => .host (.intrinsic (.ofHandle id))
  match objects.find? (·.id == id) with
  | none => panic! s!"no spec object {id}"
  | some row => row.properties.map fun
    | .data key (.intrinsic f) w e c => (key.toPropertyKey, .data (ref f) w e c)
    | .accessor key get set e c => (key.toPropertyKey, .accessor (get.elim .undef ref) (set.elim .undef ref) e c)
    | other => other.toEntry

/-- The string keys in the row of `id`. -/
def memberNames (id : Id) : List String :=
  (properties id).filterMap fun (key, _) => key.string?

/-- The objects at `freshBase` onward. -/
def freshObjects : Array Obj :=
  (fresh.map Object.toObj).toArray

/-- SetDefaultGlobalBindings on an object whose [[Prototype]] is %Object.prototype%. The prototype is
implementation-defined (§ 9.3.3); Node's and browsers' chains reach %Object.prototype%. -/
def globalObjectObj : Obj :=
  -- Use the same intrinsic as the hand-written Array.prototype.constructor.
  -- The global data property and the prototype link remain separate writable slots.
  let entry (p : Property) := match p with
    | .data key (.intrinsic "%Array%") w e c =>
      (key.toPropertyKey, CoreJS.Property.data (.host IntrinsicName.array) w e c)
    | other => other.toEntry
  { proto := some objectProto, props := globalProperties.map entry }

end CoreJS.SpecRealm

end
