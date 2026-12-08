module

public import EsmSplit.CoreJS.Value

@[expose] public section

/-! The ordinary-array path through `Array.prototype.flat`. Property reads and
presence checks remain CoreJS requests so the caller observes getters, holes
and mutations in JavaScript order.

This path supports only the default species. `Symbol.species` is not modeled,
so a CoreJS program that tries to read it stops as unknown and cannot install
or observe a replacement. The adapter assumes the host realm's
`Array[Symbol.species]` accessor has not been changed externally; it refuses a
receiver whose `constructor` is neither missing nor the intrinsic Array
constructor. Its brand checks call the internal `%Array.isArray%`
operation directly, without reading the replaceable public `Array.isArray`
property. -/

namespace CoreJS.ArrayFlat

structure Cursor where
  array : WVal
  length : Nat
  depth : Nat
  index : Nat := 0

structure Flat where
  cursors : List Cursor := []
  values : List WVal := []
  count : Nat := 0

inductive Stage where
  | receiver (array : WVal) (depth : Nat)
  | length (array : WVal) (depth : Nat) (root : Bool)
  | constructor
  | present (cursor : Cursor)
  | item (depth : Nat)
  | brand (item : WVal) (depth : Nat)

inductive Pending where
  | flat (flat : Flat) (stage : Stage)
  | result

abbrev Next := Request × Option Pending

/-- Start the modeled `Array.prototype.flat` path for an ordinary array. -/
def start (fn : String) (array : WVal) (args : List WVal) : Option Next := do
  if fn != "Array.prototype.flat" then none
  let depth ← match args.headD (.prim .undef) with
    | .prim .undef => some 1
    | .prim (.num n) =>
      if n == Float.ofNat n.toUInt64.toNat then some n.toUInt64.toNat else none
    | _ => none
  return (.call (.host IntrinsicName.arrayIsArray) (.prim .undef) [array], some (.flat {} (.receiver array depth)))

def next (flat : Flat) : List Cursor → Next
  | [] => (.prim (.sparseArray []) flat.values.reverse, some .result)
  | cursor :: rest =>
    if cursor.index < cursor.length then
      let pending := {flat with cursors := {cursor with index := cursor.index + 1} :: rest}
      (.has (.prim (.str (toString cursor.index))) cursor.array, some (.flat pending (.present cursor)))
    else next flat rest

def append (flat : Flat) (value : WVal) : Next :=
  if flat.count < 4294967295 then
    next {flat with count := flat.count + 1, values := value :: flat.values} flat.cursors
  else (.unknown "Array.flat exceeds the modeled array length", none)

def resumeFlat (flat : Flat) (stage : Stage) (value : WVal) : Next :=
  match stage, value with
  | .receiver array depth, .prim (.bool true) =>
    (.get array (.prim (.str "length")), some (.flat flat (.length array depth true)))
  | .length array depth root, .prim (.num n) =>
    let length := n.toUInt64.toNat
    if n != Float.ofNat length || length > 4294967295 then
      (.unknown "unsupported Array.flat source length", none)
    else
      let flat := {flat with cursors := {array, length, depth} :: flat.cursors}
      if root then (.get array (.prim (.str "constructor")), some (.flat flat .constructor))
      else next flat flat.cursors
  | .constructor, .host "Array.prototype.constructor" | .constructor, .host IntrinsicName.array
  | .constructor, .prim .undef => next flat flat.cursors
  | .present cursor, .prim (.bool true) =>
    (.get cursor.array (.prim (.str (toString cursor.index))), some (.flat flat (.item cursor.depth)))
  | .present _, .prim (.bool false) => next flat flat.cursors
  | .item 0, value => append flat value
  | .item (depth + 1), value =>
    (.call (.host IntrinsicName.arrayIsArray) (.prim .undef) [value], some (.flat flat (.brand value depth)))
  | .brand item depth, .prim (.bool true) =>
    (.get item (.prim (.str "length")), some (.flat flat (.length item depth false)))
  | .brand item _, .prim (.bool false) => append flat item
  | _, _ => (.unknown "unsupported Array.flat receiver or species", none)

/-- Resume one observable operation. `WVal` keeps handed objects opaque to the
adapter while allowing the caller to preserve their identity. -/
def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .flat flat stage, value => resumeFlat flat stage value
  | .result, value => (.done value, none)

end CoreJS.ArrayFlat

end
