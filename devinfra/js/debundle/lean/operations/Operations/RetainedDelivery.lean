module

public import Operations.CallbackBinding
public import EsmSplit.CoreJS.StateMatch
public import EsmSplit.CoreJS.VisibleCallback

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackDelivery

open CoreJS CoreJS.HoistedFunctionLink

variable {w : World} {n : Nat} {k : BindingSpec} {s : State w} {msg : Told} {o : Obj}

/-- Keep the actual request, not a predicted callback result. In particular
the callback may throw after writing the captured cell. -/
structure DeliveryFor (issue : Nat → CoreJS.Request → M w Told)
    (k : BindingSpec) (o : Obj) (n : Nat) (msg : Told) (s : State w) where
  receiver : WVal
  args : List WVal
  entered : State w
  asked : talk msg s = .ok (.call (.handle k.slot) receiver args) entered
  before : CallbackHandle.Holds entered k.slot k.callback o
  result : Except Val Told
  next : State w
  called : attempt (issue n (.call (.handle k.slot) receiver args)) entered = .ok result next
  event : Told
  after : State w
  reported : toldOf result next = .ok event after
  kept : CallbackHandle.Holds after k.slot k.callback o
  value : Val
  written : after.cellAt k.cell = some ⟨some value, true⟩

variable {issue : Nat → CoreJS.Request → M w Told}

theorem DeliveryFor.prepend (e : DeliveryFor issue k o n msg s) {reply : Except Val Val} {t : State w}
    (tail : ReplyFor issue k.slot n e.event e.after reply t) :
    ReplyFor issue k.slot (n + 1) msg s reply t :=
  .call e.asked e.called e.reported tail

def deliverFor (issue : Nat → CoreJS.Request → M w Told)
    (k : BindingSpec) (o : Obj) (n : Nat) (msg : Told) (s : State w)
    (held : CallbackHandle.Holds s k.slot k.callback o) :
    Except String (DeliveryFor issue k o n msg s) := do
  match ask : talk msg s with
  | .ok (.call (.handle slot) receiver args) entered =>
    let .isTrue same := (inferInstance : Decidable (slot = k.slot)) | throw "wrong reentry slot"
    have asked : talk msg s = .ok (.call (.handle k.slot) receiver args) entered := same ▸ ask
    match ran : attempt (issue n (.call (.handle k.slot) receiver args)) entered with
    | .ok result next =>
      match reported : toldOf result next with
      | .ok event after =>
        let .isTrue slotOk := (inferInstance : Decidable
          (after.world.handed.findIdx? (· == k.callback) = some k.slot)) | throw "lost callback slot"
        match found : after.objAt k.callback with
        | some actual =>
          let some ⟨eq⟩ := StateMatch.objMatch actual o | throw "changed retained closure"
          match cell : after.cellAt k.cell with
          | some ⟨some value, true⟩ =>
            return ⟨receiver, args, entered, asked, held.after_talk asked, result, next,
              ran, event, after, reported, ⟨slotOk, eq ▸ found⟩, value, cell⟩
          | _ => throw "missing mutable capture"
        | none => throw "lost retained object"
      | _ => throw "callback report failed"
    | _ => throw "callback did not return or throw"
  | _ => throw "missing retained delivery"

/-- Propagating the primitive reported by the callback leaves the captured
write and canonical handle in the actual state returned by the conversation. -/
theorem DeliveryFor.rethrow (e : DeliveryFor issue k o (n + 1) msg s) {v : Primitive} {t : State w}
    (reported : e.event = .threw (.prim v))
    (host : talk (.threw (.prim v)) e.after = .ok (.throw (.prim v)) t) :
    ReplyFor issue k.slot (n + 2) msg s (.error v.val) t ∧
      t.cellAt k.cell = some ⟨some e.value, true⟩ ∧ CallbackHandle.Holds t k.slot k.callback o := by
  rw [← reported] at host
  refine ⟨e.prepend (.threw host rfl), ?_, e.kept.after_talk host⟩
  rw [talk_apply] at host
  rw [← (Res.ok.inj host).2]
  exact e.written

end EsmSplit.Approaches.Operations.CallbackDelivery

end
