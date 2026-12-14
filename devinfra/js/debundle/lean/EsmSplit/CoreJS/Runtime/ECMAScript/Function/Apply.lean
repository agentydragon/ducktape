module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Function.prototype.apply checks its target before inspecting the argument
list. Nullish lists are empty. The array-like path reads length once, then
uses ordinary property reads for each index, including holes. Object lengths
can reenter JavaScript before the first index is read. -/

namespace CoreJS.ApplyArrayLike

structure Arguments where
  target : WVal
  thisArg : WVal
  arrayLike : WVal

structure Items extends Arguments where
  index : Nat
  length : Nat
  reversed : List WVal := []

inductive Method where
  | exotic | valueOf | toString

structure Conversion where
  args : Arguments
  receiver : WVal
  method : Method

inductive Pending where
  | callable (args : Arguments)
  | length (args : Arguments)
  | method (c : Conversion)
  | methodType (c : Conversion) (fn : WVal)
  | converted (c : Conversion)
  | item (items : Items)
  | result

abbrev Next := Request × Option Pending

def notCallable : Next :=
  (.throw (.error .type "Function.prototype.apply target is not callable"), none)

def readArguments (args : Arguments) : Next :=
  match args.arrayLike with
  | .prim .null | .prim .undef => (.call args.target args.thisArg [], some .result)
  | .host _ | .handle _ => (.get args.arrayLike (.prim (.str "length")), some (.length args))
  | _ => (.unknown "unsupported apply argument list", none)

/-- The world supplies the callable identities it recognizes in its own state.
A modeled handle can be classified with the evaluator's non-observable typeof request. -/
def start (hostCallable : String → Bool) (target thisArg arrayLike : WVal) : Next :=
  let args : Arguments := ⟨target, thisArg, arrayLike⟩
  match target with
  | .handle _ => (.prim .valueTypeof [target], some (.callable args))
  | .host name =>
    if hostCallable name then readArguments args
    else (.unknown "cannot establish that the apply host target is callable", none)
  | .prim _ | .error .. | .wellKnownSymbol _ => notCallable

/-- Issue one indexed Get per evaluator conversation step. Each step spends
one unit of converse fuel, so only visited indices cost work. A getter can
throw before the budget runs out even when length is very large. -/
def nextItem (items : Items) : Next :=
  if items.index == items.length then
    (.call items.target items.thisArg items.reversed.reverse, some .result)
  else
    (.get items.arrayLike (.prim (.str (toString items.index))), some (.item items))

/-- ToLength after ToPrimitive. Only a primitive reply may start iteration. -/
def converted (args : Arguments) : WVal → Next
  | .prim (.bigint _) => (.throw (.error .type "cannot convert a BigInt to a number"), none)
  | .prim p =>
    match toLength p with
    | .ok length => nextItem {toArguments := args, index := 0, length}
    | .error (.error kind message) => (.throw (.error kind message), none)
    | .error (.unknown reason) => (.unknown reason, none)
  | .wellKnownSymbol _ => (.throw (.error .type "cannot convert a symbol to a number"), none)
  | _ => (.unknown "unsupported apply length conversion", none)

/-- OrdinaryToPrimitive with the number hint. Delay every lookup until the
previous getter and any call have finished. A present exotic hook never
falls through to the ordinary methods. -/
def fallback (c : Conversion) : Next :=
  match c.method with
  | .valueOf =>
    (.get c.receiver (.prim (.str "toString")), some (.method {c with method := .toString}))
  | .exotic | .toString => (.throw (.error .type "cannot convert object to primitive value"), none)

def gotMethod (c : Conversion) (method : WVal) : Next :=
  match c.method, method with
  | .exotic, .prim .undef | .exotic, .prim .null =>
    (.get c.receiver (.prim (.str "valueOf")), some (.method {c with method := .valueOf}))
  | _, .handle _ => (.prim .valueTypeof [method], some (.methodType c method))
  | _, .host name =>
    -- The intrinsic Object.prototype.valueOf returns the receiver unchanged.
    if name == IntrinsicName.prototypeMethod "Object.prototype" "valueOf" then fallback c
    else (.unknown "unsupported host apply length method", none)
  | _, _ => fallback c

def resume (pending : Pending) (reply : Told) : Next :=
  match pending, reply with
  | _, .threw value => (.throw value, none)
  | .callable args, .value (.prim (.str "function")) => readArguments args
  | .callable _, .value (.prim (.str "object")) => notCallable
  | .length args, .value receiver@(.handle _) =>
    (.get receiver (.wellKnownSymbol .toPrimitive), some (.method ⟨args, receiver, .exotic⟩))
  | .length args, .value v => converted args v
  | .method c, .value method => gotMethod c method
  | .methodType c fn, .value (.prim (.str "function")) =>
    let hint : List WVal := match c.method with
      | .exotic => [.prim (.str "number")]
      | _ => []
    (.call fn c.receiver hint, some (.converted c))
  | .methodType c _, .value (.prim (.str "object")) => fallback c
  | .converted c, .value (.handle _) | .converted c, .value (.error ..) => fallback c
  | .converted c, .value v => converted c.args v
  | .item items, .value value =>
    nextItem {items with index := items.index + 1, reversed := value :: items.reversed}
  | .result, .value value => (.done value, none)
  | _, _ => (.unknown "unexpected Function.prototype.apply observation", none)

end CoreJS.ApplyArrayLike

end
