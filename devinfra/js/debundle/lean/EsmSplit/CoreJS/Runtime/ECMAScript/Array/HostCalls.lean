module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Callbacks
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Concat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Includes
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Push

public section

/-! Route the Array calls shared by startup worlds. Each world keeps its own
pending stack so callbacks can reenter it while a builtin is in progress. -/

namespace CoreJS.ArrayHostCalls

inductive Pending where
  | callbacks (pending : ArrayCallbacks.Pending)
  | concat (pending : ArrayConcat.Pending)
  | includes (pending : ArrayIncludes.Pending)
  | push (pending : ArrayPush.Pending)

abbrev Next := Request × Option Pending

def includesIdentity : String := "Array.prototype.includes"

def recognizes (fn : String) : Bool :=
  fn == includesIdentity || fn == "Array.prototype.concat" || fn == "Array.prototype.push" ||
    (ArrayCallbacks.start fn (.prim .undef) [.prim .undef]).isSome

private def wrap (tag : α → Pending) (next : Request × Option α) : Next :=
  (next.1, next.2.map tag)

def start (fn : String) (receiver : WVal) (args : List WVal) : Option Next :=
  if fn == includesIdentity then wrap .includes <$> ArrayIncludes.start receiver args
  else if let some next := ArrayCallbacks.start fn receiver args then some (wrap .callbacks next)
  else if let some next := ArrayConcat.start fn receiver args then some (wrap .concat next)
  else wrap .push <$> ArrayPush.start fn receiver args

def resume (pending : Pending) (reply : Told) (forwarded : Request) : Next :=
  match pending, reply with
  | .includes p, reply => wrap .includes (ArrayIncludes.resume p reply)
  | .callbacks p, .value value => wrap .callbacks (ArrayCallbacks.resume p value)
  | .concat p, .value value => wrap .concat (ArrayConcat.resume p value)
  | .push p, .value value => wrap .push (ArrayPush.resume p value)
  | _, _ => (forwarded, none)

end CoreJS.ArrayHostCalls

end
