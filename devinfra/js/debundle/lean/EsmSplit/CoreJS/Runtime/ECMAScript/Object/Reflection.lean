module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.Object.Properties

@[expose] public section

/-! Own-key reflection and descriptor results for Object and Reflect. -/

namespace CoreJS

variable {W : World}

inductive OwnKeyKind where
  | all | names | symbols

def OwnKeyKind.ofIntrinsic? : String → Option OwnKeyKind
  | IntrinsicName.reflectOwnKeys => some .all
  | IntrinsicName.objectGetOwnPropertyNames => some .names
  | IntrinsicName.objectGetOwnPropertySymbols => some .symbols
  | _ => none

def OwnKeyKind.value (kind : OwnKeyKind) (key : PropertyKey) : Option Val :=
  match key with
  | .str name => if kind matches .symbols then none else some (.str name)
  | symbol => if kind matches .names then none else symbol.symbolValue?

def OwnKeyKind.values (kind : OwnKeyKind) (object : Obj) : List Val :=
  -- For the symbol suffix, indexes do not affect the answer. In particular,
  -- no synthetic typed-array indexes need to be materialized.
  let keys := if kind matches .symbols then object.props.map Prod.fst else object.orderedOwnKeys
  keys.filterMap kind.value

/-- Reflect.ownKeys requires an object. The two Object methods instead box
primitives, of which only strings have own keys. -/
def reflectedOwnKeys (kind : OwnKeyKind) (target : Val) : M W Val :=
  match target with
  | .obj a => do
    let o ← getObj a
    constructArray (kind.values o)
  | .host _ | .error .. => unknown "own-key reflection requires the opaque object's internal methods"
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | primitive =>
    match kind, primitive with
    | .all, _ => throwErr .type "Reflect.ownKeys requires an object"
    | .names, .str string =>
      constructArray (((List.range string.length).map fun i => .str (toString i)) ++ [.str "length"])
    | _, _ => constructArray []

/-- `FromPropertyDescriptor` creates writable, enumerable and configurable fields on a
fresh ordinary object. `shown` is the current name when the property is display-dependent. -/
def Property.descriptorObject (p : Property) (shown : Val) : Obj :=
  let fields := match p with
    | .data v writable .. => [("value", v), ("writable", .bool writable)]
    | .accessor getter setter .. => [("get", getter), ("set", setter)]
    | .named _ writable .. => [("value", shown), ("writable", .bool writable)]
  let fields := fields ++ [("enumerable", .bool p.enumerable), ("configurable", .bool p.configurable)]
  { proto := some objectProto, props := fields.map fun (k, v) => (.str k, .data v true true true) }

/-- Read the display-dependent value, if the property has one. -/
def Property.descriptorDisplay : Property → M W Val
  | .named key .. => do return .str ((← getState).display.render key)
  | _ => pure .undef

def fromPropertyDescriptor : Option Property → M W Val
  | none => pure .undef
  | some p => do
    let shown ← p.descriptorDisplay
    let addr ← alloc (p.descriptorObject shown)
    pure (.obj addr)

/-- String boxing exposes UTF-16 code units and a non-enumerable length. -/
def readStringOwnProperty (s : JSString) (k : PropertyKey) : M W (Option Property) := do
  match stringOwn s k with
  | some v => return some (.data (← lift v) false (k != .str "length") false)
  | none => return none

/-- An own descriptor read consults no prototype and calls no getter. Host objects and
engine errors have no modeled property records. -/
def getOwnPropertyDescriptor (receiver key : Val) : M W Val := do
  match receiver with
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    let k ← toKey key
    fromPropertyDescriptor (← readOwnProperty a k)
  | .str s =>
    let k ← toKey key
    fromPropertyDescriptor (← readStringOwnProperty s k)
  | .host name => unknown s!"host value {name} is inspected"
  | .error .. => unknown "an engine error is inspected"
  | _ =>
    let _ ← toKey key
    pure .undef

def definePropertiesKeys (source : Val) : M W (List PropertyKey) :=
  match source with
  | .obj _ => ownKeys source
  | .str text => pure ((List.range text.length).map (fun i => .str (toString i)) ++ [.str "length"])
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure []
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .error .. => unknown "engine error properties are inspected"
  | .host name => unknown s!"host value {name} is inspected"

def definePropertiesOwnProperty (source : Val) (key : PropertyKey) : M W (Option Property) :=
  match source with
  | .obj a => readOwnProperty a key
  | .str text => do
    match stringOwn text key with
    | some value =>
      let value ← lift value
      pure (some (.data value false (key != .str "length") false))
    | none => pure none
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure none
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .error .. => unknown "engine error properties are inspected"
  | .host name => unknown s!"host value {name} is inspected"

/-- Copy own descriptions to result entries in the order of the key snapshot. -/
def ownDescriptorEntries (read : PropertyKey → M W (Option Property)) :
    List PropertyKey → M W (List (PropertyKey × Property))
  | [] => pure []
  | key :: rest => do
    match ← read key with
    | none => ownDescriptorEntries read rest
    | some property =>
      let descriptor ← fromPropertyDescriptor (some property)
      return (key, .data descriptor true true true) :: (← ownDescriptorEntries read rest)

/-- Read the descriptors of own properties, including the virtual properties of boxed strings. -/
def ownDescriptors : Val → M W (List (PropertyKey × Property))
  | receiver@(.obj a) => do
    ownDescriptorEntries (readOwnProperty a) (← ownKeys receiver)
  | .str s =>
    let keys := (List.range s.length).map (fun i => PropertyKey.str (toString i)) ++ [.str "length"]
    ownDescriptorEntries (readStringOwnProperty s) keys
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .host name => unknown s!"host value {name} is inspected"
  | .error .. => unknown "an engine error is inspected"
  | _ => pure []

/-- Enumerate own descriptors without reading their values through getters or prototypes.
The result entries are data properties, even for the key `__proto__`. -/
def getOwnPropertyDescriptors (receiver : Val) : M W Val := do
  let props ← ownDescriptors receiver
  Val.obj <$> alloc { proto := some objectProto, props }

end CoreJS

end
