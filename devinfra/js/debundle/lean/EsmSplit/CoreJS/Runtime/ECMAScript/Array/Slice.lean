module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Slice of a modeled ordinary Array with the default species. The protocol
preserves holes and observes indexed reads in order. A custom constructor or
object-valued bound needs behavior outside this path. -/

namespace CoreJS.ArraySlice

inductive Stage where
  | brand (start finish : WVal)
  | length (start finish : WVal)
  | constructor
  | present
  | item

structure Slice where
  source : WVal
  first : Nat := 0
  index : Nat := 0
  last : Nat := 0
  values : List WVal := []
  holes : List Nat := []

inductive Pending where
  | slice (state : Slice) (stage : Stage)
  | result

abbrev Next := Request × Option Pending

def start (fn : String) (source : WVal) (args : List WVal) : Option Next := do
  guard (fn == IntrinsicName.arrayPrototypeSlice)
  return (.call (.host IntrinsicName.arrayIsArray) (.prim .undef) [source],
    some (.slice {source} (.brand (args.headD (.prim .undef)) (args[1]?.getD (.prim .undef)))))

def bound (length default : Nat) : WVal → Option Nat
  | .prim .undef => some default
  | .prim p => (relativeSliceIndex length p).toOption
  | _ => none

def key (state : Slice) : WVal := .prim (.str (toString state.index))

def next (state : Slice) : Next :=
  if state.index < state.last then (.has (key state) state.source, some (.slice state .present))
  else (.prim (.sparseArray state.holes) state.values.reverse, some .result)

def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .slice state (.brand start finish), .prim (.bool true) =>
    (.get state.source (.prim (.str "length")), some (.slice state (.length start finish)))
  | .slice state (.length start finish), .prim (.num n) =>
    let length := n.toUInt64.toNat
    if n != Float.ofNat length || length > 4294967295 then
      (.unknown "unsupported Array.slice source length", none)
    else match bound length 0 start, bound length length finish with
    | some first, some last =>
      (.get state.source (.prim (.str "constructor")),
        some (.slice {state with first, index := first, last} .constructor))
    | _, _ => (.unknown "Array.slice requires primitive bounds", none)
  | .slice state .constructor, .host IntrinsicName.array
  | .slice state .constructor, .prim .undef => next state
  | .slice state .present, .prim (.bool true) => (.get state.source (key state), some (.slice state .item))
  | .slice state .present, .prim (.bool false) =>
    next { state with
      index := state.index + 1
      holes := (state.index - state.first) :: state.holes
      values := .prim .undef :: state.values }
  | .slice state .item, item => next {state with index := state.index + 1, values := item :: state.values}
  | .result, result => (.done result, none)
  | _, _ => (.unknown "unsupported Array.slice receiver or species", none)

end CoreJS.ArraySlice

end
