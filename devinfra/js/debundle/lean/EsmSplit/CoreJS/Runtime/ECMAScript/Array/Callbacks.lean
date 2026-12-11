module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Callback traversal for map, filter, reduce and forEach on modeled Arrays.
The conversation runs callbacks and property operations in the CoreJS evaluator. -/

namespace CoreJS.ArrayCallbacks

inductive Operation where
  | filter (thisArg : WVal)
  | map (thisArg : WVal)
  | reduce (accumulator : Option WVal)
  | forEach (thisArg : WVal)

structure Traversal where
  op : Operation
  array : WVal
  callback : WVal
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
  | predicate (t : Traversal) (item : WVal)
  | returned (t : Traversal)
  | result

abbrev Next := Request × Option Pending

inductive Method where
  | filter | map | reduce | forEach

def method? : String → Option Method
  | IntrinsicName.arrayPrototypeFilter => some .filter
  | IntrinsicName.arrayPrototypeMap => some .map
  | IntrinsicName.arrayPrototypeReduce => some .reduce
  | IntrinsicName.arrayPrototypeForEach => some .forEach
  | _ => none

def start (fn : String) (array : WVal) (args : List WVal) : Option Next := do
  let callback :: rest := args | none
  let method ← method? fn
  let op : Operation := match method with
    | .filter => .filter (rest.headD (.prim .undef))
    | .map => .map (rest.headD (.prim .undef))
    | .reduce => .reduce rest.head?
    | .forEach => .forEach (rest.headD (.prim .undef))
  let traversal : Traversal := { op, array, callback }
  return (.call (.host Array.isArrayHandle) (.prim .undef) [array], some (.brand traversal))

def key (t : Traversal) : WVal := .prim (.str (toString t.index))

def next (t : Traversal) : Next :=
  if t.index < t.length then
    (.has (key t) t.array, some (.present t))
  else match t.op with
  | .reduce (some value) => (.done value, none)
  | .reduce none => (.throw (.error .type "Reduce of empty array with no initial value"), none)
  | .forEach _ => (.done (.prim .undef), none)
  -- The unexposed result of intrinsic ArraySpeciesCreate is first observable on return.
  | .filter _ | .map _ => (.prim (.sparseArray t.holes) t.values.reverse, some .result)

def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .brand t, .prim (.bool true) => (.get t.array (.prim (.str "length")), some (.length t))
  | .length t, .prim (.num n) =>
    if n == Float.ofNat n.toUInt64.toNat && n >= 0 && n <= 4294967295 then
      let t := {t with length := n.toUInt64.toNat}
      (.prim .valueTypeof [t.callback], some (.callable t))
    else (.unknown "unsupported array length", none)
  | .callable t, .prim (.str kind) =>
    if kind != "function" then (.unknown "array callback is not callable", none)
    else match t.op with
    | .filter _ | .map _ => (.get t.array (.prim (.str "constructor")), some (.constructor t))
    | _ => next t
  | .constructor t, .host IntrinsicName.array
  | .constructor t, .prim .undef => next t
  | .present t, .prim (.bool true) => (.get t.array (key t), some (.item t))
  | .present t, .prim (.bool false) =>
    match t.op with
    | .map _ => next {t with index := t.index + 1, values := .prim .undef :: t.values, holes := t.index :: t.holes}
    | _ => next {t with index := t.index + 1}
  | .item t, v =>
    let index := WVal.prim (.num (Float.ofNat t.index))
    match t.op with
    | .reduce none => next {t with index := t.index + 1, op := .reduce (some v)}
    | .reduce (some acc) => (.call t.callback (.prim .undef) [acc, v, index, t.array], some (.returned t))
    | .filter self => (.call t.callback self [v, index, t.array], some (.predicate t v))
    | .map self | .forEach self => (.call t.callback self [v, index, t.array], some (.returned t))
  | .predicate t item, result =>
    let keep := match result with
      | .prim value => (toBoolean value.val).toOption
      | .handle _ | .error .. | .wellKnownSymbol _ => some true
      | .host _ => none
    match keep with
    | some true => next {t with index := t.index + 1, values := item :: t.values}
    | some false => next {t with index := t.index + 1}
    | none => (.unknown "Array.filter predicate returned an unclassified host value", none)
  | .returned t, v =>
    let t := {t with index := t.index + 1}
    match t.op with
    | .reduce _ => next {t with op := .reduce (some v)}
    | .map _ => next {t with values := v :: t.values}
    | .forEach _ => next t
    | .filter _ => (.unknown "unexpected array callback result", none)
  | .result, v => (.done v, none)
  | _, _ => (.unknown "unsupported array receiver, callback or species constructor", none)

end CoreJS.ArrayCallbacks

end
