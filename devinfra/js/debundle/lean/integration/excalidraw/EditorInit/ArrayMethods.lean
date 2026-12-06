import EsmSplit.CoreJS.Value

open CoreJS

namespace EditorInit.ArrayMethods

inductive Operation where
  | includes
  | map (thisArg : WVal)
  | reduce (accumulator : Option WVal)
  | forEach (thisArg : WVal)

structure Traversal where
  op : Operation
  array : WVal
  argument : WVal
  length : Nat := 0
  index : Nat := 0
  values : List WVal := []
  holes : List Nat := []

inductive Pending where
  | brand (t : Traversal)
  | length (t : Traversal)
  | callable (t : Traversal)
  | constructor (t : Traversal)
  | present (t : Traversal)
  | item (t : Traversal)
  | returned (t : Traversal)
  | result

abbrev Next := Request × Option Pending

def start (fn : String) (array : WVal) (args : List WVal) : Option Next := do
  let argument :: rest := args | none
  let op : Operation ← match fn with
    | "Array.prototype.includes" => if rest.isEmpty then some .includes else none
    | "Array.prototype.map" => some (.map (rest.headD (.prim .undef)))
    | "Array.prototype.reduce" => some (.reduce rest.head?)
    | "Array.prototype.forEach" => some (.forEach (rest.headD (.prim .undef)))
    | _ => none
  return (.call (.host "intrinsic.Array.isArray") (.prim .undef) [array], some (.brand ⟨op, array, argument, 0, 0, [], []⟩))

private def key (t : Traversal) : WVal := .prim (.str (toString t.index))

private def next (t : Traversal) : Next :=
  if t.index < t.length then
    match t.op with
    | .includes => (.get t.array (key t), some (.item t))
    | _ => (.has (key t) t.array, some (.present t))
  else match t.op with
  | .reduce (some value) => (.done value, none)
  | .includes => (.done (.prim (.bool false)), none)
  | .reduce none => (.throw (.error .type "Reduce of empty array with no initial value"), none)
  | .forEach _ => (.done (.prim .undef), none)
  -- The unexposed result of intrinsic ArraySpeciesCreate is first observable on return.
  | .map _ => (.prim (.sparseArray t.holes) t.values.reverse, some .result)

/-- SameValueZero for primitives and canonical CoreJS object handles. Host and
error values whose JavaScript identity is unknown keep the comparison partial. -/
private def sameValueZero : WVal → WVal → Option Bool
  | .prim (.num a), .prim (.num b) => some (a == b || (a.isNaN && b.isNaN))
  | .prim a, .prim b => (strictEq a.val b.val).toOption
  | .handle a, .handle b => some (a == b)
  | .prim _, .handle _ | .handle _, .prim _ => some false
  | _, _ => none

def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .brand t, .prim (.bool true) => (.get t.array (.prim (.str "length")), some (.length t))
  | .length t, .prim (.num n) =>
    if n == Float.ofNat n.toUInt64.toNat && n >= 0 && n <= 4294967295 then
      let t := {t with length := n.toUInt64.toNat}
      match t.op with
      | .includes => next t
      | _ => (.prim .valueTypeof [t.argument], some (.callable t))
    else (.unknown "unsupported array length", none)
  | .callable t, .prim (.str kind) =>
    if kind != "function" then (.unknown "array callback is not callable", none)
    else match t.op with
    | .map _ => (.get t.array (.prim (.str "constructor")), some (.constructor t))
    | _ => next t
  | .constructor t, .host "Array.prototype.constructor" | .constructor t, .host "intrinsic.Array"
  | .constructor t, .prim .undef => next t
  | .present t, .prim (.bool true) => (.get t.array (key t), some (.item t))
  | .present t, .prim (.bool false) =>
    match t.op with
    | .map _ => next {t with index := t.index+1, values := .prim .undef :: t.values, holes := t.index :: t.holes}
    | _ => next {t with index := t.index+1}
  | .item t, v =>
    let index := WVal.prim (.num (Float.ofNat t.index))
    match t.op with
    | .includes =>
      match sameValueZero v t.argument with
      | some true => (.done (.prim (.bool true)), none)
      | some false => next {t with index := t.index+1}
      | none => (.unknown "unsupported identity in Array.includes", none)
    | .reduce none => next {t with index := t.index+1, op := .reduce (some v)}
    | .reduce (some acc) => (.call t.argument (.prim .undef) [acc, v, index, t.array], some (.returned t))
    | .map self | .forEach self => (.call t.argument self [v, index, t.array], some (.returned t))
  | .returned t, v =>
    let t := {t with index := t.index+1}
    match t.op with
    | .reduce _ => next {t with op := .reduce (some v)}
    | .map _ => next {t with values := v :: t.values}
    | .forEach _ => next t
    | .includes => (.unknown "unexpected callback during Array.includes", none)
  | .result, v => (.done v, none)
  | _, _ => (.unknown "unsupported array receiver, callback or species constructor", none)

end EditorInit.ArrayMethods
