module

public import EsmSplit.CoreJS.Runtime.Object.Access

@[expose] public section

/-! Reading property descriptors and applying Object.defineProperties to modeled objects. -/

namespace CoreJS

variable {W : World}

/-- [NativeError instances](https://tc39.es/ecma262/#sec-properties-of-nativeerror-instances)
inherit from the realm prototype. Neither the engine's message nor a stack
trace is specified here. Stop on either observation, including own reads. -/
def Error.descriptorFailure (proto : Addr) : Obj :=
  let err := Error.object proto none
  { err with props := ("message", .unobserved) :: err.props }

/-- [Throw an exception](https://tc39.es/ecma262/#sec-throw-an-exception).
Allocate once at the failing step, without looking up or calling the current
TypeError binding. A world without a native prototype keeps its diagnostic. -/
def rejectDescriptor {α : Type} (diagnostic : String) : M W α :=
  match Error.prototype? W.errorRealm (some .type) with
  | none => throwErr .type diagnostic
  | some proto => do
    let address ← alloc (Error.descriptorFailure proto)
    throwVal (.obj address)

def descriptorInput (v : Val) : M W Addr :=
  match v with
  | .obj .. | .error .. | .host .. => requireObj "property description" v
  | _ => rejectDescriptor "property description is not an object"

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
        rejectDescriptor s!"{k}ter must be a function"
    | none =>
      pure none
  let enumerable ← flag "enumerable"
  let configurable ← flag "configurable"
  let value ← field "value"
  let writable ← flag "writable"
  let get ← callable "get"
  let set ← callable "set"
  if (get.isSome || set.isSome) && (value.isSome || writable.isSome) then
    rejectDescriptor "a property descriptor has both accessors and a value"
  else
    pure { value, writable, get, set, enumerable, configurable }

def definePropertiesKeys (source : Val) : M W (List PropertyKey) :=
  match source with
  | .obj _ => ownKeys source
  | .str text => pure ((List.range text.length).map (fun i => .str (toString i)) ++ [.str "length"])
  | .bigint _ | .num _ | .bool _ | .symbol _ => pure []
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
  | .bigint _ | .num _ | .bool _ | .symbol _ => pure none
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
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

def defineCollectedProperties (target : Addr) : List (PropertyKey × Desc) → M W Unit
  | [] => pure ()
  | (key, descriptor) :: rest => do
    defineOwn target key descriptor
    defineCollectedProperties target rest

/-- Object.defineProperties converts the full descriptor map before defining
any property. A later definition may throw after earlier definitions have stuck. -/
def objectDefineProperties (call : Call W) (args : List Val) : M W Val := do
  let target ← requireObj "Object.defineProperties target" (args.getD 0 .undef)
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
