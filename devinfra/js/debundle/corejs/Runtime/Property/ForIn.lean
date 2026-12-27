module

public import CoreJS.Runtime.Property.Basic

@[expose] public section

/-! Property enumeration and shape snapshots for `for-in`. -/

namespace CoreJS

variable {W : World}

def ordinaryForIn (o : Obj) : Bool :=
  !o.array && o.code.isNone && o.regexp.isNone && o.integerView.isNone

/-- The own string keys in order, with enumerability retained for inherited shadowing. -/
structure ForInLevel where
  keys : List (String × Bool)
  revision : Nat

def startForInWatch (watch : Bool) (addr : Addr) (o : Obj) : M W Unit :=
  if watch && o.forInRevision.isNone then
    modifyObj addr fun o => { o with forInRevision := some 0 }
  else pure ()

def forInDepthLimit : Nat := 32

def forInLevels (watch : Bool) : Nat → Addr → M W (List ForInLevel)
  | 0, _ => resourceLimit ⟨.forInDepth, forInDepthLimit, none⟩
  | n + 1, a => do
    let obj ← getForKeyOrder a (forInLoop := true)
    if !ordinaryForIn obj then
      unknown "for-in requires an ordinary object and prototype chain"
    else
      startForInWatch watch a obj
      let keys := if watch then
        (ownPropertyKeys obj.props).filterMap fun k => do
          let name ← k.string?
          let property ← obj.props.lookup k
          return (name, property.enumerable)
        else []
      let tail ← match obj.proto with
        | some parent => forInLevels watch n parent
        | none => pure []
      pure (⟨keys, obj.forInRevision.getD 0⟩ :: tail)

def enumerableNames (levels : List ForInLevel) : List String :=
  Id.run do
    let mut visited := []
    let mut names := []
    for level in levels do
      for (name, enumerable) in level.keys do
        unless visited.contains name do
          visited := name :: visited
          if enumerable then
            names := name :: names
    return names.reverse

/-- A private table for the generated loop. Its numeric entries and length are own data. -/
def forInKeyTable (levels : List ForInLevel) : Obj :=
  let names := enumerableNames levels
  { proto := none,
    props :=
      ("length", .data (.num (Float.ofNat names.length)) false false false) ::
        names.zipIdx.map
          (fun (name, index) => (toString index, .data (.str name) false false false)),
    forInSnapshot := levels.map (·.revision) }

def forInBaseLevels (watch : Bool) : Val → M W (List ForInLevel)
  | .undef | .null => pure []
  | .obj addr => forInLevels watch forInDepthLimit addr
  | _ => unknown "for-in requires a modeled ordinary object"

def forInKeys (base : Val) : M W Val := do
  let levels ← forInBaseLevels true base
  .obj <$> alloc (forInKeyTable levels)

/-- A `for-in` snapshot is valid until an enumerated object changes its key shape or
prototype (ECMA-262, EnumerateObjectProperties). A loop body can run arbitrary code, but the next enumeration decision
stops after any such change, including a change the body subsequently reverses. -/
def checkForInKeys (base table : Val) : M W Val := do
  let table ← requireObj "for-in key table" table
  let saved := (← getNonProxyObj table).forInSnapshot
  let levels ← forInBaseLevels false base
  if saved == levels.map (·.revision) then pure .undef
  else unknown "for-in enumeration changed before the next key"

end CoreJS

end
