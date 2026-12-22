module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.Object.Access

@[expose] public section

/-! The default-species path through `Array.prototype.concat` for a modeled
ordinary Array receiver. IsConcatSpreadable, indexed presence and value reads
remain CoreJS operations, so symbol hooks, holes and inherited properties keep
their JavaScript order.

`Symbol.species` is not modeled. This path accepts only an absent receiver
constructor or the intrinsic Array constructor, and assumes the host realm's
`Array[Symbol.species]` accessor still selects that constructor. Generic
receivers, custom species and opaque host spreadables are conservatively
refused. -/

namespace CoreJS.ArrayConcat

structure Concat where
  remaining : List WVal
  count : Nat := 0
  values : List WVal := []
  holes : List Nat := []

inductive Stage where
  | brand (receiver : WVal)
  | constructor
  | spreadable (source : WVal)
  | length (source : WVal)
  | present (source : WVal) (length index : Nat)
  | item (source : WVal) (length index : Nat)

inductive Pending where
  | concat (concat : Concat) (stage : Stage)
  | result

abbrev Next := Request × Option Pending

/-- Start the modeled `Array.prototype.concat` path. -/
def start (fn : String) (receiver : WVal) (args : List WVal) : Option Next := do
  if fn != IntrinsicName.arrayPrototypeConcat then none
  let concat : Concat := { remaining := receiver :: args }
  return (.call (.host Array.isArrayHandle) (.prim .undef) [receiver],
    some (.concat concat (.brand receiver)))

def nextSource (concat : Concat) : Next :=
  match concat.remaining with
  | [] => (.prim (.sparseArray concat.holes) concat.values.reverse, some .result)
  | source :: remaining =>
    (.prim .isConcatSpreadable [source],
      some (.concat {concat with remaining} (.spreadable source)))

def nextIndex (concat : Concat) (source : WVal) (length index : Nat) : Next :=
  if index < length then
    (.has (.prim (.str (toString index))) source,
      some (.concat concat (.present source length index)))
  else nextSource concat

def add (concat : Concat) (value : WVal) : Option Concat :=
  if concat.count < 4294967295 then
    some {concat with count := concat.count + 1, values := value :: concat.values}
  else none

def resumeConcat (concat : Concat) (stage : Stage) (value : WVal) : Next :=
  match stage, value with
  | .brand receiver, .prim (.bool true) =>
    (.get receiver (.prim (.str "constructor")), some (.concat concat .constructor))
  | .brand _, _ => (.unknown "Array.concat requires an ordinary array receiver", none)
  | .constructor, .host IntrinsicName.array
  | .constructor, .prim .undef => nextSource concat
  | .constructor, _ => (.unknown "Array.concat requires the intrinsic array species", none)
  | .spreadable source, .prim (.bool true) =>
    (.get source (.prim (.str "length")), some (.concat concat (.length source)))
  | .spreadable source, .prim (.bool false) =>
    match add concat source with
    | some concat => nextSource concat
    | none => (.unknown "Array.concat result length exceeds an ordinary array's limit", none)
  | .length source, .prim (.num n) =>
    let length := n.toUInt64.toNat
    if n >= 0 && n == Float.ofNat length && concat.count + length <= 4294967295 then
      nextIndex concat source length 0
    else (.unknown "unsupported length of spreadable Array.concat source", none)
  | .length _, _ => (.unknown "unsupported length of spreadable Array.concat source", none)
  | .present source length index, .prim (.bool true) =>
    (.get source (.prim (.str (toString index))),
      some (.concat concat (.item source length index)))
  | .present source length index, .prim (.bool false) =>
    let hole := concat.count
    match add concat (.prim .undef) with
    | some concat =>
      let concat := {concat with holes := hole :: concat.holes}
      nextIndex concat source length (index + 1)
    | none => (.unknown "Array.concat result length exceeds an ordinary array's limit", none)
  | .item source length index, item =>
    match add concat item with
    | some concat => nextIndex concat source length (index + 1)
    | none => (.unknown "Array.concat result length exceeds an ordinary array's limit", none)
  | _, _ => (.unknown "unexpected Array.concat observation", none)

/-- Resume one observable operation, retaining source values as opaque handles. -/
def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .concat concat stage, value => resumeConcat concat stage value
  | .result, value => (.done value, none)

end CoreJS.ArrayConcat

namespace CoreJS

variable {W : World}

/-- IsConcatSpreadable reads the hook before falling back to the array brand.
The heap models ordinary objects. Opaque objects may be Proxies or have unmodeled prototypes. -/
def concatSpreadable (call : Call W) : Val → M W Val
  | .obj a => do
    let hook ← getProp call (.obj a) (.symbol (.wellKnown .isConcatSpreadable))
    if hook == .undef then arrayIsArray (.obj a)
    else return .bool (← lift (toBoolean hook W.hostObject))
  | .host _ | .error .. => unknown "unrepresented object in Array.concat spreadability"
  | _ => pure (.bool false)

end CoreJS

end
