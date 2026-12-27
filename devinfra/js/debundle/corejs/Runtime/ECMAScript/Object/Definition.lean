module

public import CoreJS.Runtime.Property.Access

@[expose] public section

/-! Reading property descriptors and applying Object.defineProperties to modeled objects. -/

namespace CoreJS

variable {W : World}

def descriptorInput (v : Val) : M W Addr :=
  match v with
  | .obj .. | .error .. | .host .. => requireObj "property description" v
  | _ => Error.raiseTypeUnobserved "property description is not an object"

/-- Classify only after all observable field reads and callable checks.
The only rejected combination is a mixture of data and accessor fields. -/
def Desc.fromFields? (enumerable configurable : Option Bool) (value : Option Val)
    (writable : Option Bool) (get set : Option Val) : Option Desc :=
  match value, writable, get, set with
  | none, none, none, none => some ⟨.generic, enumerable, configurable⟩
  | some v, w, none, none => some ⟨.data (.value v w), enumerable, configurable⟩
  | none, some w, none, none => some ⟨.data (.writable w), enumerable, configurable⟩
  | none, none, some g, s => some ⟨.accessor (.getter g s), enumerable, configurable⟩
  | none, none, none, some s => some ⟨.accessor (.setter s), enumerable, configurable⟩
  | _, _, _, _ => none

def requireDesc : Option Desc → M W Desc
  | some d => pure d
  | none => Error.raiseTypeUnobserved "a property descriptor has both accessors and a value"

/-- [ToPropertyDescriptor](https://tc39.es/ecma262/#sec-topropertydescriptor).
For modeled descriptors, read each present field in order, including inherited
getters. Reject a bad getter before looking for a setter. Check for a mixture
of data and accessor fields only after both reads. Opaque host values and
unsupported lookups stop before a rejection can be inferred. -/
def toDesc (call : Call W) (v : Val) : M W Desc := do
  let a ← descriptorInput v
  let field (k : String) : M W (Option Val) := do
    if (← lookupProp a k).isSome then
      some <$> getProp call v (.str k)
    else
      pure none
  let flag (k : String) : M W (Option Bool) := do
    match ← field k with
    | some x =>
      some <$> lift (toBoolean x W.hostObject)
    | none =>
      pure none
  let callable (k : String) : M W (Option Val) := do
    match ← field k with
    | some (.host name) =>
      unknown s!"host value {name} is inspected"
    | some (.error ..) =>
      unknown "an engine error is inspected"
    | some .undef =>
      pure (some .undef)
    | some f =>
      if isCallable (← getState) f then
        pure (some f)
      else
        Error.raiseTypeUnobserved s!"{k}ter must be a function"
    | none =>
      pure none
  let enumerable ← flag "enumerable"
  let configurable ← flag "configurable"
  let value ← field "value"
  let writable ← flag "writable"
  let get ← callable "get"
  let set ← callable "set"
  requireDesc (Desc.fromFields? enumerable configurable value writable get set)

def definePropertiesKeys (source : Val) : M W (List PropertyKey) :=
  match source with
  | .obj _ => ownKeys source
  | .str text => pure ((List.range text.length).map (fun i => .str (toString i)) ++ [.str "length"])
  | .bigint _ | .num _ | .bool _ | .symbol _ => pure []
  | .checkerSymbol _ _ => unknown "checker symbol properties are inspected"
  | .undef | .null => Error.nullishToObject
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
  | .bigint _ | .num _ | .bool _ | .symbol _ => pure none
  | .checkerSymbol _ _ => unknown "checker symbol properties are inspected"
  | .undef | .null => Error.nullishToObject
  | .error .. => unknown "engine error properties are inspected"
  | .host name => unknown s!"host value {name} is inspected"

def propertyKeyValue : PropertyKey → Val
  | .str name => .str name
  | .symbol id => .symbol id

/-- Collect every enumerable own property descriptor before changing the target.
The own-key list is a snapshot; each property's enumerability and value are read
when its key is reached. -/
def collectDefineProperties (call : Call W) (source : Val) : List PropertyKey → M W (List (PropertyKey × Desc))
  | [] => pure []
  | key :: rest => do
    match ← definePropertiesOwnProperty source key with
    | some own =>
      if own.enumerable then do
        let descriptor ← getProp call source (propertyKeyValue key)
        let descriptor ← toDesc call descriptor
        return (key, descriptor) :: (← collectDefineProperties call source rest)
      else
        collectDefineProperties call source rest
    | none => collectDefineProperties call source rest

/-- Both APIs validate the target before converting the key or reading the
descriptor. Opaque objects require internal methods we cannot observe. -/
def definitionTarget (name : String) (v : Val) : M W Addr :=
  match v with
  | .obj .. | .error .. | .host .. => requireObj name v
  | _ => Error.raiseTypeUnobserved s!"{name} is not an object"

/-- Only [[DefineOwnProperty]] refusal becomes false. Abrupt conversions
and unsupported writes never enter this continuation. -/
def defineProperty (call : Call W) (reflect : Bool) (args : List Val) : M W Val := do
  let name := if reflect then "Reflect.defineProperty target" else "Object.defineProperty target"
  let a ← definitionTarget name (args.getD 0 .undef)
  let k ← toKey (args.getD 1 .undef)
  let desc ← toDesc call (args.getD 2 .undef)
  defineOwnWith a k desc
    (fun why => if reflect then pure (.bool false) else Error.raiseTypeUnobserved why)
    fun update => do
      writeObj a update
      pure (if reflect then .bool true else .obj a)

def defineCollectedProperties (target : Addr) : List (PropertyKey × Desc) → M W Unit
  | [] => pure ()
  | (key, descriptor) :: rest => do
    defineOwnWith target key descriptor Error.raiseTypeUnobserved (writeObj target)
    defineCollectedProperties target rest

/-- Object.defineProperties converts the full descriptor map before defining
any property. A later definition may throw after earlier definitions have stuck. -/
def objectDefineProperties (call : Call W) (args : List Val) : M W Val := do
  let target ← definitionTarget "Object.defineProperties target" (args.getD 0 .undef)
  let source := args.getD 1 .undef
  let keys ← definePropertiesKeys source
  let descriptors ← collectDefineProperties call source keys
  defineCollectedProperties target descriptors
  pure (args.getD 0 .undef)

/-- Create a fresh ordinary object with the supplied prototype. -/
def objectCreate (args : List Val) : M W Val := do
  let parent ←
    match args.getD 0 .undef with
    | .null => pure none
    | v => some <$> requireObj "object prototype" v
  if (args.getD 1 .undef) matches .undef then
    .obj <$> alloc { proto := parent, props := [] }
  else
    unknown "Object.create with properties"

end CoreJS

end
