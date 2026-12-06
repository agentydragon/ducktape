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

structure Concat where
  remaining : List WVal
  count : Nat := 0
  values : List WVal := []
  holes : List Nat := []

inductive ConcatStage where
  | brand (receiver : WVal)
  | constructor
  | spreadable (source : WVal)
  | length (source : WVal)
  | present (source : WVal) (length index : Nat)
  | item (source : WVal) (length index : Nat)

structure Push where
  array : WVal
  remaining : List WVal
  index : Nat := 0

inductive PushStage where
  | brand
  | length
  | written
  | descriptor
  | writable
  | updatedLength

inductive Pending where
  | brand (t : Traversal)
  | length (t : Traversal)
  | callable (t : Traversal)
  | constructor (t : Traversal)
  | present (t : Traversal)
  | item (t : Traversal)
  | returned (t : Traversal)
  | concat (c : Concat) (stage : ConcatStage)
  | push (p : Push) (stage : PushStage)
  | result

abbrev Next := Request × Option Pending

def start (fn : String) (array : WVal) (args : List WVal) : Option Next := do
  if fn == "Array.prototype.concat" then
    return (.call (.host "intrinsic.Array.isArray") (.prim .undef) [array],
      some (.concat { remaining := array :: args } (.brand array)))
  if fn == "Array.prototype.push" then
    return (.call (.host "intrinsic.Array.isArray") (.prim .undef) [array],
      some (.push { array, remaining := args } .brand))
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
  | .prim a, .prim b => some (a.sameValueZero b)
  | .handle a, .handle b => some (a == b)
  | .prim _, .handle _ | .handle _, .prim _ => some false
  | _, _ => none

private def concatNext (c : Concat) : Next :=
  match c.remaining with
  | [] => (.prim (.sparseArray c.holes) c.values.reverse, some .result)
  | source :: remaining =>
    (.prim .isConcatSpreadable [source], some (.concat {c with remaining} (.spreadable source)))

private def concatIndex (c : Concat) (source : WVal) (length index : Nat) : Next :=
  if index < length then
    (.has (.prim (.str (toString index))) source, some (.concat c (.present source length index)))
  else concatNext c

private def concatAdd (c : Concat) (value : WVal) : Concat :=
  {c with count := c.count + 1, values := value :: c.values}

/-- The result has the intrinsic array species and remains private through all
source reads. Missing indices advance its length without defining a property. -/
private def concatResume (c : Concat) (stage : ConcatStage) (value : WVal) : Next :=
  match stage, value with
  | .brand receiver, .prim (.bool true) =>
    (.get receiver (.prim (.str "constructor")), some (.concat c .constructor))
  | .brand _, _ => (.unknown "Array.concat requires an ordinary array receiver", none)
  | .constructor, .host "Array.prototype.constructor" | .constructor, .host "intrinsic.Array"
  | .constructor, .prim .undef => concatNext c
  | .constructor, _ => (.unknown "Array.concat requires the intrinsic array species", none)
  | .spreadable source, .prim (.bool true) =>
    (.get source (.prim (.str "length")), some (.concat c (.length source)))
  | .spreadable source, .prim (.bool false) =>
    if c.count < 4294967295 then concatNext (concatAdd c source)
    else (.unknown "Array.concat result length exceeds an ordinary array's limit", none)
  | .length source, .prim (.num n) =>
    let length := n.toUInt64.toNat
    if n >= 0 && n == Float.ofNat length && c.count + length <= 4294967295 then
      concatIndex c source length 0
    else (.unknown "unsupported length of spreadable Array.concat source", none)
  | .length _, _ => (.unknown "unsupported length of spreadable Array.concat source", none)
  | .present source length index, .prim (.bool true) =>
    (.get source (.prim (.str (toString index))), some (.concat c (.item source length index)))
  | .present source length index, .prim (.bool false) =>
    let next := {(concatAdd c (.prim .undef)) with holes := c.count :: c.holes}
    concatIndex next source length (index + 1)
  | .item source length index, item => concatIndex (concatAdd c item) source length (index + 1)
  | _, _ => (.unknown "unexpected Array.concat observation", none)

private def pushNext (p : Push) : Next :=
  match p.remaining with
  | value :: remaining =>
    if p.index < 4294967295 then
      (.set p.array (.prim (.str (toString p.index))) value,
        some (.push {p with remaining, index := p.index + 1} .written))
    else (.unknown "Array.push exceeds the largest array length", none)
  | [] =>
    (.prim .getOwnPropertyDescriptor [p.array, .prim (.str "length")], some (.push p .descriptor))

/-- Indexed Set grows the ordinary array in place. The final Set of `length`
is represented only when that writable data property already has the same value. -/
private def pushResume (p : Push) (stage : PushStage) (value : WVal) : Next :=
  match stage, value with
  | .brand, .prim (.bool true) => (.get p.array (.prim (.str "length")), some (.push p .length))
  | .brand, _ => (.unknown "Array.push requires an ordinary array receiver", none)
  | .length, .prim (.num n) =>
    let index := n.toUInt64.toNat
    if n >= 0 && n == Float.ofNat index && index <= 4294967295 then pushNext {p with index}
    else (.unknown "unsupported Array.push length", none)
  | .written, .prim .undef => pushNext p
  | .descriptor, desc@(.handle _) => (.get desc (.prim (.str "writable")), some (.push p .writable))
  | .writable, .prim (.bool true) =>
    (.get p.array (.prim (.str "length")), some (.push p .updatedLength))
  | .updatedLength, .prim (.num n) =>
    if n == Float.ofNat p.index then (.done value, none)
    else (.unknown "Array.push requires an additional array length change", none)
  | .writable, .prim (.bool false) => (.unknown "Array.push requires a writable array length", none)
  | _, _ => (.unknown "unexpected Array.push observation", none)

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
  | .concat c stage, v => concatResume c stage v
  | .push p stage, v => pushResume p stage v
  | .result, v => (.done v, none)
  | _, _ => (.unknown "unsupported array receiver, callback or species constructor", none)

end EditorInit.ArrayMethods
