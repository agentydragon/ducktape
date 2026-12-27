module

public import CoreJS.Preserve.PropertyWrite
public import CoreJS.Runtime.ECMAScript.Array.Concat
public import CoreJS.Runtime.ECMAScript.Array.Construction
public import CoreJS.Runtime.ECMAScript.Array.Snapshot
public import CoreJS.Runtime.ECMAScript.Array.Sort
public import CoreJS.Runtime.ECMAScript.Collections.Operations
public import CoreJS.Runtime.ECMAScript.Error.Calls
public import CoreJS.Runtime.ECMAScript.Startup.ArraySort
public import CoreJS.Runtime.ECMAScript.String.Iterator
public import CoreJS.Runtime.ECMAScript.Symbol
public import CoreJS.Runtime.Operators

public section

/-! # `Keeps` for collections, arrays, symbols and errors -/

namespace CoreJS

variable {W : World} {V : Nat → Prop}

/-! ## Runtime.Operators -/

keeps_rule observeGlobalTypeof

private theorem plain_result {e : Except Abort Val} (h : ∀ v, e = .ok v → v.nodes = []) : Visible V e := by
  cases e with
  | ok v => intro node mem; rw [h v rfl] at mem; cases mem
  | error _ => simp

@[grind ←] theorem visible_unop {s : State W} {op : UnOp} {a : Val} : Visible V (unop s op a) :=
  plain_result fun v h => by
    cases op <;> simp only [unop, Functor.map, Except.map, pure, Except.pure] at h
    all_goals
      repeat' (split at h)
      all_goals cases h <;> rfl

private theorem visible_binopNumeric {op : BinOp} {a b : Val} {host : HostIdentity → Option HostObjectIdentity} :
    Visible V (binopNumeric op a b host) :=
  plain_result fun v h => by
    cases op <;> simp only [binopNumeric, Functor.map, Except.map, bind, Except.bind, pure, Except.pure] at h
    all_goals
      repeat' (split at h)
      all_goals cases h <;> rfl

private theorem visible_bigintArith {op : BinOp} {a b : Int} : Visible V (bigintArith op a b) :=
  plain_result fun v h => by
    simp only [bigintArith, Functor.map, Except.map] at h
    split at h <;> cases h <;> rfl

@[grind ←] theorem visible_binop {op : BinOp} {a b : Val} {host : HostIdentity → Option HostObjectIdentity} :
    Visible V (binop op a b host) := by
  unfold binop
  repeat' split
  all_goals first | exact visible_binopNumeric | exact visible_bigintArith | simp

/-! ## Runtime.ECMAScript.Array.Construction -/

@[grind ←] theorem visible_arrayElements {values : List Val} {property : Val × Nat → PropertyKey × Property}
    (h : Visible V values) (hp : Visible V property) : Visible V (values.zipIdx.map property) :=
  .map fun entry mem => hp entry (h.zipIdx entry mem)

@[grind =] theorem collectionObject_proto {kind : CollectionKind} : (collectionObject kind).proto = some (collectionProto kind) := rfl
@[grind =] theorem collectionObject_props {kind : CollectionKind} : (collectionObject kind).props = [] := rfl
@[grind =] theorem collectionObject_code {kind : CollectionKind} : (collectionObject kind).code = none := rfl
@[grind ←] theorem visible_collectionObject {kind : CollectionKind} (zero : V 0) : Visible V (collectionObject kind) := by
  cases kind <;> unfold collectionObject <;> grind
@[grind ←] theorem visible_collectionKind {kind : CollectionKind} : Visible V (collectionObject kind).kind := by
  cases kind <;> simp [collectionObject]

attribute [local grind =] constructedArrayObject

@[grind ←] theorem visible_constructedArray {args : List Val} (zero : V 0) (h : Visible V args) :
    Visible V (constructedArray? args) := by
  unfold constructedArray?
  grind (gen := 16)

keeps_rule constructArray
keeps_rule arrayBrand induction depth
keeps_rule arrayIsArray

/-! ## Runtime.ECMAScript.Array.Snapshot -/

keeps_rule checkArrayIteratorNext
keeps_rule readDenseArrayWith
keeps_rule readDenseArray

/-! ## Runtime.ECMAScript.Array.Sort -/

keeps_rule arraySortKey
keeps_rule writeArraySortItem
keeps_rule writeArraySortOrder
keeps_rule replayArraySort
keeps_rule sortDistinctStringRecords
keeps_rule arrayNumericSortKey
keeps_rule sortNumericTuples

/-! ## Runtime.ECMAScript.Startup.ArraySort -/

keeps_rule ECMAScriptStartup.ArraySort.replay
keeps_rule ECMAScriptStartup.ArraySort.distinctStringRecords
keeps_rule ECMAScriptStartup.ArraySort.numericTuples

/-! ## Runtime.ECMAScript.Error.Calls -/

keeps_rule Error.allocate

/-! ## Runtime.ECMAScript.Symbol -/

keeps_rule allocSymbol
keeps_rule symbolCreate
keeps_rule symbolFor
keeps_rule symbolKeyFor

/-! ## Runtime.ECMAScript.Array.Concat -/

keeps_rule concatSpreadable

/-! ## Runtime.ECMAScript.String.Iterator -/

keeps_rule readStringIterator

/-! ## Runtime.ECMAScript.Collections.Operations -/

@[grind ←] theorem visible_setKey {v : Val} (h : Visible V v) : Visible V (SetKey.ofVal? v) := by
  unfold SetKey.ofVal?
  grind

@[grind ←] theorem visible_insertMapEntry {key : SetKey} {v : Val} {entries : List (SetKey × Val)}
    (hk : Visible V key) (hv : Visible V v) (h : Visible V entries) : Visible V (insertMapEntry key v entries) := by
  induction entries with
  | nil => simp [insertMapEntry, hk, hv]
  | cons entry rest ih => unfold insertMapEntry; grind

@[grind ←] theorem visible_withMapValueCursor {cursor : MapValueCursor} {o : Obj} (hc : Visible V cursor)
    (h : Visible V o) : Visible V (o.withMapValueCursor cursor) := by
  unfold Obj.withMapValueCursor
  grind

keeps_rule readSet
keeps_rule setAdd
keeps_rule setHas
keeps_rule setSize
keeps_rule readMap
keeps_rule mapHas
keeps_rule mapValues
keeps_rule iteratorResult
keeps_rule arrayValuesSource
keeps_rule arrayValues
keeps_rule valueAtCursor
keeps_rule valueIteratorNext
keeps_rule mapGet
keeps_rule mapSet
keeps_rule weakSetHas
keeps_rule weakSetAdd
keeps_rule CollectionCall.run
keeps_rule guardCollectionInput
keeps_rule primitiveSetInput
keeps_rule primitiveSetEntries
keeps_rule constructPrimitiveSet
keeps_rule readMapEntryProperty
keeps_rule readMapPair
keeps_rule mapEntries
keeps_rule constructMap
keeps_rule weakSetKeys
keeps_rule constructWeakSet
keeps_rule checkEmptyWeakMapInput
keeps_rule constructEmptyWeakMap

end CoreJS

end
