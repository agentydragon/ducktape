module

public import Operations.RetainedDelivery
public import EsmSplit.CoreJS.HostDispatchClient

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackDelivery

open CoreJS CoreJS.HoistedFunctionLink

variable {w : World} {n : Nat} {k : BindingSpec} {s : State w} {msg : Told} {o : Obj}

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
