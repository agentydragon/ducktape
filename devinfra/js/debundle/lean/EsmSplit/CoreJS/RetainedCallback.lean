module

public import EsmSplit.CoreJS.Reachability
public import EsmSplit.CoreJS.Split

@[expose] public section

/-! The reader in `operations/fixtures/callback_registration`. A host may ask
to call a handed function immediately or retain the handle across a write.
This checks each request, without predicting which requests a browser makes. -/

namespace CoreJS.RetainedCallback

-- Registration reads its own regions and leaves the intrinsic heap untouched.
attribute [local cbv_opaque] builtins

variable {W : World}

def reader : Func :=
  .mk (.binding ⟨1, "read"⟩) .normal false [] [.ret (.var "value")]

/-- The ordinary reader delegates to its captured binding, including
when that binding is still in the temporal dead zone. -/
theorem call_reader {s : State W} {a : Addr} {o : Obj} {closed : Env}
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed [])) (n : Nat) :
    callFn (n + 4) (.obj a) .undef [] s = readVar closed "value" s := by
  have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, atObj, ordinary]
  have dispatch : callFn (n + 4) (.obj a) .undef [] s =
      runLocalCall (callFn (n + 3)) (execStmts (n + 3)) reader closed .undef [] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, atObj, Option.bind_some, ordinary, get, code]
    rfl
  rw [dispatch]
  let inner := { closed with this := Val.undef }
  change (((readVar inner "value" >>= fun x => pure (Flow.ret x)) >>= fun flow =>
    match flow with
    | .normal => execStmts (n + 2) inner []
    | other => pure other) >>= Flow.functionResult) s = _
  change _ = readVar inner "value" s
  cases h : readVar inner "value" s <;> simp only [M.bind_apply, h] <;> rfl

/-- Ordinary dispatch enters the closure and reads its captured address.
No part of the host or the caller's store changes during the call. -/
theorem call_reads {s : State W} {a cell : Addr} {o : Obj} {closed : Env} {v : Val}
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell)
    (live : s.cellAt cell = some ⟨some v, true⟩) (n : Nat) :
    callFn (n + 4) (.obj a) .undef [] s = .ok v s := by
  rw [call_reader atObj ordinary code]
  simp only [readVar, capture, M.bind_apply, getState, live]
  rfl

/-- The same request interpreter and dispatch that `converse` uses. -/
def invoke (fuel slot : Nat) : M W Told :=
  perform (callFn fuel) (construct fuel) hostCode [] (.call (.handle slot) (.prim .undef) [])

private theorem reply {s : State W} {slot : Nat} {a : Addr} {v : Primitive} {fuel : Nat}
    (held : s.world.handed[slot]? = some a)
    (call : callFn fuel (.obj a) .undef [] s = .ok v.val s) :
    invoke fuel slot s = .ok (.value (.prim v)) s := by
  have resolve : fromW (.handle slot) s = .ok (.obj a) s := by simp [fromW, held]
  change ((fromW (.handle slot) >>= fun fn => callFn fuel fn .undef [] >>= fun result =>
    toW result >>= fun out => pure (Told.value out)) s) = _
  simp only [M.bind_apply, resolve, call]
  cases v <;> rfl

/-- One handle and one mutable cell. The first call leaves exactly the state
in which the writer runs. The second call starts in that write's successor. -/
def Observations (s : State W) (slot : Nat) (writer : Env) (cell : Addr)
    (before after : Primitive) (fuel : Nat) : Prop :=
  let t := s.assign cell after.val
  invoke fuel slot s = .ok (.value (.prim before)) s ∧
  writeVar writer "value" after.val s = .ok () t ∧
  invoke fuel slot t = .ok (.value (.prim after)) t

theorem across_write {s : State W} {slot : Nat} {a cell : Addr} {o : Obj} {closed writer : Env}
    {before : Primitive} (held : s.world.handed[slot]? = some a)
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell)
    (target : writer.vars.lookup "value" = some cell)
    (live : s.cellAt cell = some ⟨some before.val, true⟩) (after : Primitive) (n : Nat) :
    Observations s slot writer cell before after (n + 4) := by
  refine ⟨reply held (call_reads atObj ordinary code capture live n), ?_, ?_⟩
  · simp only [writeVar, target, M.bind_apply, getState, live]
    rfl
  · have updated : (s.assign cell after.val).cellAt cell = some ⟨some after.val, true⟩ := by
      rw [State.cellAt_assign_self, live]
      rfl
    exact reply held (call_reads (s := s.assign cell after.val) atObj ordinary code capture updated n)

/-- Reading a snapshot would return the old primitive. Even allowing a
different final state, that cannot be the retained callback's reply. -/
theorem Observations.no_snapshot {s : State W} {slot fuel : Nat} {writer : Env} {cell : Addr}
    {before after : Primitive} (seen : Observations s slot writer cell before after fuel)
    (changed : before ≠ after) (t : State W) :
    invoke fuel slot (s.assign cell after.val) ≠ .ok (.value (.prim before)) t := by
  rw [seen.2.2]
  simp [Ne.symm changed]

def owner : Env := ⟨[("value", ⟨1, 0⟩), ("read", ⟨2, 0⟩)], .undef, none⟩

def original : LinkedUnit := (1, .funDecl reader, owner)

/-- Allocate the two declarations, hoist the reader before initializing its
capture, then hand the function object to the host. -/
def register (unit : LinkedUnit) : M W WVal := do
  let decl := Stmt.decl .let_ "value" (.bool false)
  let frames ← declareTops [(0, decl), (1, .funDecl reader)]
  let env := bundleEnv [decl, .funDecl reader] frames
  initFunctions [unit]
  let _ ← runUnit 2 env 0 decl
  toW (← readVar env "read")

private def Registered (result : Res W WVal) : Prop :=
  match result with
  | .ok (.handle 0) s =>
    match s.objAt ⟨2, 0⟩ with
    | some o =>
      s.world.handed[0]? = some ⟨2, 0⟩ ∧ o.proxy = none ∧
      o.code = some (.closure reader ⟨[("value", ⟨1, 0⟩)], .undef, none⟩ []) ∧
      s.cellAt ⟨1, 0⟩ = some ⟨some (.bool false), true⟩
    | none => False
  | _ => False

/-- A host step can remember a handle in private state without changing the
table that resolves handles or the store that the closure reads. -/
def withHostState (s : State W) (state : W.σ) : State W :=
  { s with world := { s.world with state } }

private theorem observations_of_registered {result : Res W WVal} (ready : Registered result) :
    ∃ s, result = .ok (.handle 0) s ∧ s.world.handed[0]? = some ⟨2, 0⟩ ∧
      ∀ state n, Observations (withHostState s state) 0 owner ⟨1, 0⟩ (.bool false) (.bool true) (n + 4) := by
  unfold Registered at ready
  split at ready
  · rename_i s
    refine ⟨s, rfl, ?_⟩
    split at ready
    · rename_i o found
      obtain ⟨held, ordinary, code, live⟩ := ready
      refine ⟨held, fun state n => ?_⟩
      exact across_write (s := withHostState s state) (writer := owner) (before := .bool false)
        held found ordinary code rfl rfl live (.bool true) n
    · contradiction
  · contradiction

/-- The ordered hoist supplies one concrete reader for every later value
of the host's private state. Its handle still names the original object. -/
theorem ordered_hoist_host (W : World) {moved : LinkedUnit} (same : SameUnit original moved) :
    register (W := W) original = register moved ∧
    ∃ s, register moved (initialState W 2 []) = .ok (.handle 0) s ∧ s.world.handed[0]? = some ⟨2, 0⟩ ∧
      ∀ state n, Observations (withHostState s state) 0 owner ⟨1, 0⟩ (.bool false) (.bool true) (n + 4) := by
  have transfer : register (W := W) original = register moved := by
    unfold register
    rw [initFunctions_same (W := W) (.cons same .nil)]
  refine ⟨transfer, ?_⟩
  rw [← transfer]
  apply observations_of_registered
  cbv

/-- A concrete witness from the initial state for every world. The ordered
move's unit agreement transfers the hoist, including its live capture.
The owner still performs the write. -/
theorem ordered_hoist (W : World) {moved : LinkedUnit} (same : SameUnit original moved) (n : Nat) :
    register (W := W) original = register moved ∧
    ∃ s, register moved (initialState W 2 []) = .ok (.handle 0) s ∧
      Observations s 0 owner ⟨1, 0⟩ (.bool false) (.bool true) (n + 4) := by
  obtain ⟨transfer, s, sent, _, seen⟩ := ordered_hoist_host W same
  exact ⟨transfer, s, sent, seen s.world.state n⟩

end CoreJS.RetainedCallback

end
