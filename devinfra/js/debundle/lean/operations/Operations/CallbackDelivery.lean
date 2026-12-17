module

public import Operations.ReplyTree
public import Operations.RetainedDelivery

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackDelivery

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree

variable {w : World} {p q : Program} {d : Display} {n : Nat} {k : BindingSpec}
  {spec : Protocol} {s : State w} {msg : Told} {o : Obj}

structure Handoff (k : BindingSpec) (c : Cursor p q w d n spec) where
  argument : spec.arguments = [.obj k.callback]
  fallback : hostFallback c.atCall spec.operation k.callback
  obj : Obj
  captured : k.captures obj
  handed : State w
  sent : toW (.obj k.callback) c.atCall = .ok (.handle k.slot) handed
  held : CallbackHandle.Holds handed k.slot k.callback obj

def handoff (k : BindingSpec) (c : Cursor p q w d n spec) : Except String (Handoff k c) := do
  let .isTrue arg := (inferInstance : Decidable (spec.arguments = [.obj k.callback]))
    | throw "different callback argument"
  let .isTrue host := (inferInstance : Decidable (hostFallback c.atCall spec.operation k.callback = true))
    | throw "expected an external call"
  match found : c.atCall.objAt k.callback with
  | none => throw "missing callback"
  | some obj =>
    let .isTrue captured := (inferInstance : Decidable (k.captures obj = true))
      | throw "different captured binding"
    let ⟨slot, handed, ⟨sent, held⟩⟩ := handoffWitness found
    let .isTrue same := (inferInstance : Decidable (slot = k.slot)) | throw "different handed slot"
    return ⟨arg, host, obj, captured, handed, same ▸ sent, same ▸ held⟩

/-- The startup API uses the same delivery checks with the recursive interpreter. -/
abbrev Delivery := DeliveryFor (w := w) startupRequest

abbrev deliver := deliverFor (w := w) startupRequest

theorem Delivery.prepend (e : Delivery k o n msg s) {reply : Except Val Val} {t : State w}
    (tail : RetainedReply k.slot n e.event e.after reply t) :
    RetainedReply k.slot (n + 1) msg s reply t :=
  DeliveryFor.prepend e tail

theorem Delivery.rethrow (e : Delivery k o (n + 1) msg s) {v : Primitive} {t : State w}
    (reported : e.event = .threw (.prim v))
    (host : talk (.threw (.prim v)) e.after = .ok (.throw (.prim v)) t) :
    RetainedReply k.slot (n + 2) msg s (.error v.val) t ∧
      t.cellAt k.cell = some ⟨some e.value, true⟩ ∧ CallbackHandle.Holds t k.slot k.callback o :=
  DeliveryFor.rethrow e reported host

end EsmSplit.Approaches.Operations.CallbackDelivery

end
