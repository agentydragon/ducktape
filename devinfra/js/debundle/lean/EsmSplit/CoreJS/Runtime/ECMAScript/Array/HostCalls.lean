module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Callbacks
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Concat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Flat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Includes
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Push
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Sequence
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Slice

public section

/-! The executable Array methods and their resumable requests. -/

namespace CoreJS.ArrayHostCalls

inductive Pending where
  | callbacks (pending : ArrayCallbacks.Pending)
  | concat (pending : ArrayConcat.Pending)
  | includes (pending : ArrayIncludes.Pending)
  | push (pending : ArrayPush.Pending)
  | flat (pending : ArrayFlat.Pending)
  | sequence (pending : ArraySequence.Pending)
  | slice (pending : ArraySlice.Pending)

abbrev Next := Request × Option Pending

def includesIdentity : String := IntrinsicName.arrayPrototypeIncludes

def recognizes (fn : String) : Bool :=
  fn == includesIdentity || fn == IntrinsicName.arrayPrototypeConcat || fn == IntrinsicName.arrayPrototypePush ||
    (ArrayCallbacks.method? fn).isSome ||
    [IntrinsicName.arrayPrototypeFlat, IntrinsicName.arrayPrototypeSlice, IntrinsicName.arrayPrototypeJoin,
      IntrinsicName.arrayPrototypeReverse].contains fn

private def wrap (tag : α → Pending) (next : Request × Option α) : Next :=
  (next.1, next.2.map tag)

def start (fn : String) (receiver : WVal) (args : List WVal) : Option Next :=
  if fn == includesIdentity then some <| (ArrayIncludes.start receiver args).map (wrap .includes)
    |>.getD (.unknown "unsupported Array.prototype.includes arguments", none)
  else if let some next := ArrayCallbacks.start fn receiver args then some (wrap .callbacks next)
  else if let some next := ArrayConcat.start fn receiver args then some (wrap .concat next)
  else if let some next := ArrayPush.start fn receiver args then some (wrap .push next)
  else if let some next := ArraySlice.start fn receiver args then some (wrap .slice next)
  else if let some next := ArraySequence.start fn receiver args then some (wrap .sequence next)
  else wrap .flat <$> ArrayFlat.start fn receiver args

def resume (pending : Pending) (reply : Told) (forwarded : Request) : Next :=
  match pending, reply with
  | .includes p, reply => wrap .includes (ArrayIncludes.resume p reply)
  | .callbacks p, .value value => wrap .callbacks (ArrayCallbacks.resume p value)
  | .concat p, .value value => wrap .concat (ArrayConcat.resume p value)
  | .push p, .value value => wrap .push (ArrayPush.resume p value)
  | .flat p, .value v => wrap .flat (ArrayFlat.resume p v)
  | .sequence p, .value v => wrap .sequence (ArraySequence.resume p v)
  | .slice p, .value v => wrap .slice (ArraySlice.resume p v)
  | _, _ => (forwarded, none)

end CoreJS.ArrayHostCalls

end
