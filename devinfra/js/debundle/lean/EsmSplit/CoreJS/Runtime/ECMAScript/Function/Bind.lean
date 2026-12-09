module

public import EsmSplit.CoreJS.Runtime

public section

/-! Modeled bound functions forward ordinary calls to a modeled function
with the remembered receiver and arguments. Ordinary targets require own
prototype, name, and length keys. The supported native target, Object.setPrototypeOf,
uses observed length and name metadata. The model declines constructing bound functions. -/

open CoreJS

namespace CoreJS.BoundFunctions

structure Call where
  target : WVal
  thisArg : WVal
  prefixArgs : List WVal

structure Entry extends Call where
  name : JSString
  length : Nat

structure State where
  entries : Array Entry := #[]

inductive Pending where
  | targetType (call : Call)
  | targetKeys (call : Call)
  | targetLength (call : Call)
  | targetName (call : Call) (length : Nat)

abbrev Next := Request × Option Pending × State

private def identityPrefix := "CoreJS.boundFunction."

private def identity (index : Nat) : String := identityPrefix ++ toString index

private def index? (name : String) : Option Nat := do
  let index ← (← name.dropPrefix? identityPrefix).toString.toNat?
  guard (name == identity index)
  return index

/-- The evaluator's state-independent classifiers recognize this private
namespace. Call and property observations also check the allocated index. -/
def isIdentity (name : String) : Bool := (index? name).isSome

private def find? (state : State) (name : String) : Option Entry :=
  index? name >>= fun index => state.entries[index]?

/-- The allocated identities that a world may retain. -/
def identities (state : State) : List String :=
  (List.range state.entries.size).map identity

def read (state : State) (owner key : String) : Option WVal := do
  let bound ← find? state owner
  match key with
  | "name" => return .prim (.str bound.name)
  | "length" => return .prim (.num (Float.ofNat bound.length))
  | _ => none

def call? (state : State) (name : String) (args : List WVal) : Option Request := do
  let bound ← find? state name
  return .call bound.target bound.thisArg (bound.prefixArgs ++ args)

def start (state : State) (target : WVal) (args : List WVal) : Next :=
  let call : Call := ⟨target, args.headD (.prim .undef), args.drop 1⟩
  match target with
  | .handle _ =>
    (.prim .valueTypeof [target], some (.targetType call), state)
  | .host IntrinsicName.objectSetPrototypeOf =>
    (.get target (.prim (.str "length")), some (.targetLength call), state)
  | _ => (.unknown "Function.prototype.bind requires a modeled function", none, state)

private def boundLength (value : WVal) (prefixLength : Nat) : Option Nat := do
  let .prim (.num n) := value | none
  if n.isInf then none else
  let limit := Float.ofNat 9007199254740991
  if n < -limit || n > limit then none else
  some (max (0 : Int) (Num.truncInt n - Int.ofNat prefixLength)).toNat

private def boundName : WVal → JSString
  | .prim (.str name) => JSString.text "bound " ++ name
  | _ => JSString.text "bound "

def resume (state : State) (pending : Pending) (reply : Told) : Next :=
  match pending, reply with
  | _, .threw value => (.throw value, none, state)
  | .targetType call, .value (.prim (.str "function")) =>
    (.keys call.target, some (.targetKeys call), state)
  | .targetType _, .value _ =>
    (.unknown "Function.prototype.bind target is not a modeled ordinary function", none, state)
  | .targetKeys call, .keys keys =>
    if ["prototype", "name", "length"].all keys.contains then
      (.get call.target (.prim (.str "length")), some (.targetLength call), state)
    else (.unknown "Function.prototype.bind requires an ordinary function with own prototype, name, and length",
      none, state)
  | .targetLength call, .value value =>
    match boundLength value call.prefixArgs.length with
    | some length => (.get call.target (.prim (.str "name")), some (.targetName call length), state)
    | none => (.unknown "Function.prototype.bind target has unsupported length metadata", none, state)
  | .targetName call length, .value name =>
    let entry : Entry := {toCall := call, name := boundName name, length}
    (.done (.host (identity state.entries.size)), none, {entries := state.entries.push entry})
  | _, _ => (.unknown "unexpected Function.prototype.bind observation", none, state)

end CoreJS.BoundFunctions

end
