module

public import Operations.ReplyTree

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackDelivery

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree

/-- The captured lexical name need not be either public spelling. -/
structure BindingSpec where
  callback : Addr
  slot : Nat
  lexical : String
  cell : Addr
  exported : String
  alias : String

def BindingSpec.aliases (k : BindingSpec) (cells : EntryExports.Bindings) : Prop :=
  (k.exported, k.cell) ∈ cells ∧ (k.alias, k.cell) ∈ cells

def aliases (k : BindingSpec) (cells : EntryExports.Bindings) : Except String (PLift (k.aliases cells)) := do
  let .isTrue ok := (inferInstance : Decidable
    ((k.exported, k.cell) ∈ cells ∧ (k.alias, k.cell) ∈ cells)) | throw "different public cell"
  return ⟨ok⟩

def BindingSpec.captures (k : BindingSpec) (o : Obj) : Bool :=
  match o.code with
  | some (.closure _ env _) => env.vars.lookup k.lexical == some k.cell
  | _ => false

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

/-- Keep the actual request, not a predicted callback result. In particular
the callback may throw after writing the captured cell. -/
structure Delivery (k : BindingSpec) (o : Obj) (n : Nat) (msg : Told) (s : State w) where
  receiver : WVal
  args : List WVal
  entered : State w
  asked : talk msg s = .ok (.call (.handle k.slot) receiver args) entered
  before : CallbackHandle.Holds entered k.slot k.callback o
  result : Except Val Told
  next : State w
  called : attempt (perform (callFn n) (construct n) hostCode []
    (.call (.handle k.slot) receiver args)) entered = .ok result next
  event : Told
  after : State w
  reported : toldOf result next = .ok event after
  kept : CallbackHandle.Holds after k.slot k.callback o
  value : Val
  written : after.cellAt k.cell = some ⟨some value, true⟩

theorem Delivery.prepend (e : Delivery k o n msg s) {reply : Except Val Val} {t : State w}
    (tail : RetainedReply k.slot n e.event e.after reply t) :
    RetainedReply k.slot (n + 1) msg s reply t :=
  .call e.asked e.called e.reported tail

def deliver (k : BindingSpec) (o : Obj) (n : Nat) (msg : Told) (s : State w)
    (held : CallbackHandle.Holds s k.slot k.callback o) :
    Except String (Delivery k o n msg s) := do
  match ask : talk msg s with
  | .ok (.call (.handle slot) receiver args) entered =>
    let .isTrue same := (inferInstance : Decidable (slot = k.slot)) | throw "wrong reentry slot"
    have asked : talk msg s = .ok (.call (.handle k.slot) receiver args) entered := same ▸ ask
    match ran : attempt (perform (callFn n) (construct n) hostCode []
        (.call (.handle k.slot) receiver args)) entered with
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
theorem Delivery.rethrow (e : Delivery k o (n + 1) msg s) {v : Primitive} {t : State w}
    (reported : e.event = .threw (.prim v))
    (host : talk (.threw (.prim v)) e.after = .ok (.throw (.prim v)) t) :
    RetainedReply k.slot (n + 2) msg s (.error v.val) t ∧
      t.cellAt k.cell = some ⟨some e.value, true⟩ ∧ CallbackHandle.Holds t k.slot k.callback o := by
  rw [← reported] at host
  refine ⟨e.prepend (.threw host rfl), ?_, e.kept.after_talk host⟩
  rw [talk_apply] at host
  rw [← (Res.ok.inj host).2]
  exact e.written

end EsmSplit.Approaches.Operations.CallbackDelivery

end
