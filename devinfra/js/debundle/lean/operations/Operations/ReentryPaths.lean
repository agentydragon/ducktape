module

public import Operations.TreePrefix
public import Operations.RetainedAlias

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReentryPaths

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree

/-- One retained boolean delivery, followed by a host decision. The
callback writes its argument before returning false or throwing. -/
structure Contract where
  callback : Addr
  slot : Nat
  live : Addr

def Contract.registration (k : Contract) : Protocol :=
  ⟨"register", .undef, [.obj k.callback], [.returned (.bool true), .raised (.str "closed")]⟩

def Contract.message (k : Contract) : Told :=
  .host "register" (.prim .undef) [.handle k.slot] false

def Contract.ask (k : Contract) (arg : Bool) : CoreJS.Request :=
  .call (.handle k.slot) (.prim .undef) [.prim (.bool arg)]

def report (arg : Bool) : Told :=
  if arg then .threw (.prim (.str "delivery")) else .value (.prim (.bool false))

variable {p q : Program} {h : TreePrefix.Host} {path : List Reply} {d : Display}
  {k : Contract} {n : Nat} {arg : Bool}

def AtBoundary (k : Contract) (o : Obj) (s : State (h.world path)) (v : Val) (log : List String) : Prop :=
  CallbackHandle.Holds s k.slot k.callback o ∧
  s.cellAt k.live = some ⟨some v, true⟩ ∧ s.world.state = log

def boundary (k : Contract) (o : Obj) (s : State (h.world path)) (v : Val) (log : List String) :
    Except String (PLift (AtBoundary k o s v log)) := do
  let .isTrue same := (inferInstance : Decidable
    (s.world.handed.findIdx? (· == k.callback) = some k.slot ∧
      s.cellAt k.live = some ⟨some v, true⟩ ∧ s.world.state = log))
    | throw "wrong slot, live cell or history"
  match found : s.objAt k.callback with
  | none => throw "missing callback"
  | some obj =>
    let some ⟨eq⟩ := StateMatch.objMatch obj o | throw "changed callback"
    return ⟨⟨same.1, eq ▸ found⟩, same.2⟩

structure Delivery (c : Cursor p q (h.world path) d n k.registration) (arg : Bool) where
  obj : Obj
  fallback : hostFallback c.atCall "register" k.callback
  allocated : c.atCall.objAt k.callback = some obj
  handed : State (h.world path)
  sent : toW (.obj k.callback) c.atCall = .ok (.handle k.slot) handed
  initial : AtBoundary k obj handed .null []
  entered : State (h.world path)
  asked : talk k.message handed = .ok (k.ask arg) entered
  before : AtBoundary k obj entered .null ["register"]
  result : Except Val Told
  next : State (h.world path)
  called : attempt (perform (callFn n) (construct n) hostCode [] (k.ask arg)) entered = .ok result next
  reported : toldOf result next = .ok (report arg) next
  written : AtBoundary k obj next (.bool arg) ["register"]

variable {c : Cursor p q (h.world path) d n k.registration}

theorem Delivery.retained (e : Delivery c arg) {reply : Except Val Val} {t : State (h.world path)}
    (rest : RetainedReply k.slot n (report arg) e.next reply t) :
    RetainedReply k.slot (n + 1) k.message e.handed reply t :=
  .call e.asked e.called e.reported rest

def deliver (c : Cursor p q (h.world path) d n k.registration) (arg : Bool) :
    Except String (Delivery c arg) := do
  let .isTrue route := (inferInstance : Decidable (hostFallback c.atCall "register" k.callback = true))
    | throw "not a retained host call"
  match found : c.atCall.objAt k.callback with
  | none => throw "missing callback allocation"
  | some obj =>
    let ⟨slot, handed, ⟨sent, _⟩⟩ := handoffWitness found
    let .isTrue same := (inferInstance : Decidable (slot = k.slot)) | throw "wrong handed slot"
    let ⟨initial⟩ ← boundary k obj handed .null []
    match ask : talk k.message handed with
    | .ok (.call (.handle j) (.prim .undef) [.prim (.bool b)]) entered =>
      let .isTrue request := (inferInstance : Decidable (j = k.slot ∧ b = arg))
        | throw "wrong callback or argument"
      have asked : talk k.message handed = .ok (k.ask arg) entered := by
        rw [request.1, request.2] at ask
        exact ask
      let ⟨before⟩ ← boundary k obj entered .null ["register"]
      match ran : attempt (perform (callFn n) (construct n) hostCode [] (k.ask arg)) entered with
      | .ok result next =>
        let ⟨written⟩ ← boundary k obj next (.bool arg) ["register"]
        let valid ← (show Except String (PLift (toldOf result next = .ok (report arg) next)) from
          match arg, result with
          | false, .ok (.value (.prim (.bool false))) => .ok ⟨rfl⟩
          | true, .error (.str "delivery") => .ok ⟨rfl⟩
          | _, _ => .error "wrong callback outcome")
        return ⟨obj, route, found, handed, same ▸ sent, initial, entered, asked, before,
          result, next, ran, valid.down, written⟩
      | _ => throw "callback did not complete"
    | _ => throw "expected retained callback"

end EsmSplit.Approaches.Operations.ReentryPaths

end
