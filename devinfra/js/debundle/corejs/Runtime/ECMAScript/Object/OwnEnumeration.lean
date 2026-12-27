module

public import CoreJS.State.World

@[expose] public section

/-! Object.keys, Object.values, and Object.entries on a modeled object. The
own-key request captures the string key ordering once. Each descriptor is read
when its key is reached because a getter can delete or hide later properties. -/

namespace CoreJS.OwnEnumeration

inductive Kind where
  | keys
  | values
  | entries

def kindFor : HostIdentity → Option Kind
  | (.intrinsic ⟨"%Object.keys%"⟩) => some .keys
  | (.intrinsic ⟨"%Object.values%"⟩) => some .values
  | (.intrinsic ⟨"%Object.entries%"⟩) => some .entries
  | _ => none

structure Enumeration where
  object : WVal
  kind : Kind
  remaining : List String
  reversed : List WVal := []

inductive Pending where
  | snapshot (object : WVal) (kind : Kind)
  | descriptor (enumeration : Enumeration) (key : String)
  | enumerable (enumeration : Enumeration) (key : String)
  | value (enumeration : Enumeration)
  | entryValue (enumeration : Enumeration) (key : String)
  | pair (enumeration : Enumeration)
  | array

abbrev Next := Request × Option Pending

/-- The setup accepts one modeled object. The caller can decline coercion,
opaque receivers, and other argument lists before making a request. -/
def start (kind : Kind) (args : List WVal) : Option Next := do
  let [object@(.handle _)] := args | none
  return (.stringKeys object, some (.snapshot object kind))

def propertyName (key : String) : WVal := .prim (.str key)

def advance (e : Enumeration) : Next :=
  match e.remaining with
  | [] => (.prim (.sparseArray []) e.reversed.reverse, some .array)
  | key :: rest =>
    (.prim .getOwnPropertyDescriptor [e.object, propertyName key],
      some (.descriptor {e with remaining := rest} key))

def resume (pending : Pending) (reply : Told) : Next :=
  match pending, reply with
  | _, .threw value => (.throw value, none)
  | .snapshot object kind, .keys remaining => advance {object, kind, remaining}
  | .descriptor e _, .value (.prim .undef) => advance e
  | .descriptor e key, .value descriptor@(.handle _) =>
    (.get descriptor (propertyName "enumerable"), some (.enumerable e key))
  | .descriptor .., .value _ => (.unknown "invalid own property descriptor", none)
  | .enumerable e _, .value (.prim (.bool false)) => advance e
  | .enumerable e key, .value (.prim (.bool true)) =>
    match e.kind with
    | .keys => advance {e with reversed := propertyName key :: e.reversed}
    | .values => (.get e.object (propertyName key), some (.value e))
    | .entries => (.get e.object (propertyName key), some (.entryValue e key))
  | .enumerable .., .value _ => (.unknown "invalid enumerable flag", none)
  | .value e, .value value => advance {e with reversed := value :: e.reversed}
  | .entryValue e key, .value value =>
    (.prim (.sparseArray []) [propertyName key, value], some (.pair e))
  | .pair e, .value pair@(.handle _) => advance {e with reversed := pair :: e.reversed}
  | .array, .value result@(.handle _) => (.done result, none)
  | _, _ => (.unknown "unexpected own enumeration observation", none)

end CoreJS.OwnEnumeration

end
