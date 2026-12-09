module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Function.prototype.apply checks its target before inspecting the argument
list. Nullish lists are empty. The array-like path reads length once, then
uses ordinary property reads for each index, including holes. The model
admits nonnegative integral lengths up to 32768 and declines length coercion. -/

namespace CoreJS.ApplyArrayLike

structure Arguments where
  target : WVal
  thisArg : WVal
  arrayLike : WVal

structure Items extends Arguments where
  index : Nat
  length : Nat
  reversed : List WVal := []

inductive Pending where
  | callable (args : Arguments)
  | length (args : Arguments)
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

def nextItem (items : Items) : Next :=
  if items.index == items.length then
    (.call items.target items.thisArg items.reversed.reverse, some .result)
  else
    (.get items.arrayLike (.prim (.str (toString items.index))), some (.item items))

def resume (pending : Pending) (reply : Told) : Next :=
  match pending, reply with
  | _, .threw value => (.throw value, none)
  | .callable args, .value (.prim (.str "function")) => readArguments args
  | .callable _, .value (.prim (.str "object")) => notCallable
  | .length args, .value (.prim (.num n)) =>
    let length := n.toUInt64.toNat
    if n == Float.ofNat length && length ≤ 32768 then
      nextItem {toArguments := args, index := 0, length}
    else (.unknown "unsupported apply argument count", none)
  | .length _, .value _ => (.unknown "unsupported apply length conversion", none)
  | .item items, .value value =>
    nextItem {items with index := items.index + 1, reversed := value :: items.reversed}
  | .result, .value value => (.done value, none)
  | _, _ => (.unknown "unexpected Function.prototype.apply observation", none)

end CoreJS.ApplyArrayLike

end
