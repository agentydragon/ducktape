module

public import EsmSplit.CoreJS.CallbackReader
public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.ScopeKernel

@[expose] public section

/-! The reader in `operations/fixtures/callback_registration`. A host may ask
to call a handed function immediately or retain the handle across a write.
This checks each request, without predicting which requests a browser makes. -/

namespace CoreJS.RetainedCallback

-- Registration reads its own regions and leaves the intrinsic heap untouched.
attribute [local cbv_opaque] builtins

variable {W : World}

open Machine in
/-- Both returning a value and unwinding a throw cross the same two
frames. The final tick observes the result with an empty stack. -/
theorem returning (m : M W Val) (env : Env) (n : Nat) (s : State W) :
    (((Next.over [.retStmt, .stmtsRest env []] <$> guarded (do give (.val (← m)))) >>=
      Machine.run (n + 3) >>= Ret.flow?) >>= Flow.functionResult) s = m s := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s <;> rfl

open Machine in
theorem call_reader {s : State W} {a : Addr} {o : Obj} {closed : Env}
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed [])) (n : Nat) :
    Machine.call (n + 7) (.obj a) .undef [] s = readVar closed "value" s := by
  simp only [Machine.call, Machine.dispatch, continuation?, getState, atObj, Option.bind_some, code,
    dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, ordinary,
    M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
  let inner := { closed with this := Val.undef }
  exact returning (readVar inner "value") inner n s

/-- Ordinary dispatch enters the closure and reads its captured address.
No part of the host or the caller's store changes during the call. -/
theorem call_reads {s : State W} {a cell : Addr} {o : Obj} {closed : Env} {v : Val}
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell)
    (live : s.cellAt cell = some ⟨some v, true⟩) (n : Nat) :
    Machine.call (n + 7) (.obj a) .undef [] s = .ok v s := by
  rw [call_reader atObj ordinary code]
  simp only [readVar, capture, M.bind_apply, getState, live]
  rfl

/-- The same request interpreter and dispatch that `Machine.converse` uses. -/
def invokeMachine (fuel slot : Nat) : M W Told :=
  perform (Machine.call fuel) (fun f => Machine.construct fuel f f) hostCode []
    (.call (.handle slot) (.prim .undef) [])

private theorem reply {s : State W} {slot : Nat} {a : Addr} {v : Primitive} {fuel : Nat}
    (held : s.world.handed[slot]? = some a)
    (call : Machine.call fuel (.obj a) .undef [] s = .ok v.val s) :
    invokeMachine fuel slot s = .ok (.value (.prim v)) s := by
  have resolve : fromW (.handle slot) s = .ok (.obj a) s := by simp [fromW, held]
  change ((fromW (.handle slot) >>= fun fn => Machine.call fuel fn .undef [] >>= fun result =>
    toW result >>= fun out => pure (Told.value out)) s) = _
  simp only [M.bind_apply, resolve, call]
  cases v <;> rfl

theorem assigned {s : State W} {cell : Addr} {old : Option Val}
    (live : s.cellAt cell = some ⟨old, true⟩) (v : Val) :
    (s.assign cell v).cellAt cell = some ⟨some v, true⟩ := by
  rw [State.cellAt_assign_self, live]
  rfl

/-- One handle and one mutable cell. The first call leaves exactly the state
in which the writer runs. The second call starts in that write's successor. -/
def Observations (s : State W) (slot : Nat) (writer : Env) (cell : Addr)
    (before after : Primitive) (fuel : Nat) : Prop :=
  let t := s.assign cell after.val
  invokeMachine fuel slot s = .ok (.value (.prim before)) s ∧
  writeVar writer "value" after.val s = .ok () t ∧
  invokeMachine fuel slot t = .ok (.value (.prim after)) t

theorem across_write {s : State W} {slot : Nat} {a cell : Addr} {o : Obj} {closed writer : Env}
    {before : Primitive} (held : s.world.handed[slot]? = some a)
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell)
    (target : writer.vars.lookup "value" = some cell)
    (live : s.cellAt cell = some ⟨some before.val, true⟩) (after : Primitive) (n : Nat) :
    Observations s slot writer cell before after (n + 7) := by
  refine ⟨reply held (call_reads atObj ordinary code capture live n), ?_, ?_⟩
  · simp only [writeVar, target, M.bind_apply, getState, live]
    rfl
  · have updated : (s.assign cell after.val).cellAt cell = some ⟨some after.val, true⟩ :=
      assigned live after.val
    exact reply held (call_reads (s := s.assign cell after.val) atObj ordinary code capture updated n)

/-- Reading a snapshot would return the old primitive. Even allowing a
different final state, that cannot be the retained callback's reply. -/
theorem Observations.no_snapshot {s : State W} {slot fuel : Nat} {writer : Env} {cell : Addr}
    {before after : Primitive} (seen : Observations s slot writer cell before after fuel)
    (changed : before ≠ after) (t : State W) :
    invokeMachine fuel slot (s.assign cell after.val) ≠ .ok (.value (.prim before)) t := by
  rw [seen.2.2]
  simp [Ne.symm changed]

def owner : Env := ⟨[("value", ⟨1, 0⟩), ("read", ⟨2, 0⟩)], .undef, none⟩

def original : LinkedUnit := (1, .funDecl reader, owner)

/-- Hoist before the declaration. The early and initialized paths use
the same scope and differ only in when they hand over the reader. -/
def hoist (unit : LinkedUnit) : M W Env := do
  let tops := [(0, CallbackInitialization.declaration), (1, Stmt.funDecl reader)]
  let frames ← declareTops tops
  let main : Module := { name := "main", imports := [], body := tops, exports := [] }
  initFunctions [unit]
  pure { vars := main.scope frames, this := .undef }

def initializeValue (env : Env) : M W Flow :=
  inRegion 0 (Machine.execStmt 4 env CallbackInitialization.declaration)

open Machine in
/-- Reduce the four ticks once, before computing with a concrete heap.
The declaration frame forwards the actual result of initializing the cell. -/
theorem initializeValue_eq (env : Env) :
    (initializeValue env : M W Flow) =
      inRegion 0 (initVar env "value" (.bool false) >>= fun _ => pure .normal) := by
  unfold initializeValue
  apply congrArg (inRegion 0)
  funext s
  change (((Next.over [] <$> guarded (do
    initVar env "value" (.bool false)
    give (.flow .normal))) >>= Machine.run 1) >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases initVar env "value" (.bool false) s <;> rfl

def register (unit : LinkedUnit) : M W WVal := do
  let env ← hoist unit
  let _ ← initializeValue env
  toW (← readVar env "read")

private theorem hoist_same {moved : LinkedUnit} (same : SameUnit original moved) :
    hoist (W := W) original = hoist moved := by
  obtain ⟨id, stmt, env⟩ := moved
  obtain ⟨hid, hs, agree⟩ := same
  change 1 = id at hid
  change Stmt.funDecl reader = stmt at hs
  subst id
  subst stmt
  change Agree (Stmt.funDecl reader).free owner env at agree
  have init : (initFunction original : M W Unit) = initFunction (1, .funDecl reader, env) := by
    unfold original initFunction
    exact congrArg (inRegion 1)
      (M.bind_congr (makeFunc_agree (agree.mono fun x hx => by simp [Stmt.free, hx])) fun v =>
        initVar_agree (agree.vars reader.name (by simp [Stmt.free])) v)
  unfold hoist initFunctions
  rw [init]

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

private theorem unpack {result : Res W WVal} (ready : Registered result) :
    ∃ s o, result = .ok (.handle 0) s ∧
      s.objAt ⟨2, 0⟩ = some o ∧ s.world.handed[0]? = some ⟨2, 0⟩ ∧ o.proxy = none ∧
      o.code = some (.closure reader ⟨[("value", ⟨1, 0⟩)], .undef, none⟩ []) ∧
      s.cellAt ⟨1, 0⟩ = some ⟨some (.bool false), true⟩ := by
  unfold Registered at ready
  split at ready
  · rename_i s
    split at ready
    · rename_i o found
      exact ⟨s, o, rfl, found, ready⟩
    · contradiction
  · contradiction

/-- A concrete handle and live capture, independent of subsequent calls. -/
theorem registered_reader (W : World) :
    ∃ s o, register original (initialState W 2 []) = .ok (.handle 0) s ∧
      s.objAt ⟨2, 0⟩ = some o ∧ s.world.handed[0]? = some ⟨2, 0⟩ ∧ o.proxy = none ∧
      o.code = some (.closure reader ⟨[("value", ⟨1, 0⟩)], .undef, none⟩ []) ∧
      s.cellAt ⟨1, 0⟩ = some ⟨some (.bool false), true⟩ := by
  apply unpack
  simp only [register, initializeValue_eq]
  cbv

/-- The ordered hoist supplies one concrete reader for every later value
of the host's private state. Its handle still names the original object. -/
theorem ordered_hoist_host (W : World) {moved : LinkedUnit} (same : SameUnit original moved) :
    register (W := W) original = register moved ∧
    ∃ s, register moved (initialState W 2 []) = .ok (.handle 0) s ∧ s.world.handed[0]? = some ⟨2, 0⟩ ∧
      ∀ state n, Observations (withHostState s state) 0 owner ⟨1, 0⟩ (.bool false) (.bool true) (n + 7) := by
  have transfer : register (W := W) original = register moved := by
    unfold register
    rw [hoist_same same]
  refine ⟨transfer, ?_⟩
  rw [← transfer]
  obtain ⟨s, o, sent, found, held, ordinary, code, live⟩ := registered_reader W
  refine ⟨s, sent, held, fun state n => ?_⟩
  exact across_write (s := withHostState s state) (writer := owner) (before := .bool false)
    held found ordinary code rfl rfl live (.bool true) n

/-- A concrete witness from the initial state for every world. The ordered
move's unit agreement transfers the hoist, including its live capture.
The owner still performs the write. -/
theorem ordered_hoist (W : World) {moved : LinkedUnit} (same : SameUnit original moved) (n : Nat) :
    register (W := W) original = register moved ∧
    ∃ s, register moved (initialState W 2 []) = .ok (.handle 0) s ∧
      Observations s 0 owner ⟨1, 0⟩ (.bool false) (.bool true) (n + 7) := by
  obtain ⟨transfer, s, sent, _, seen⟩ := ordered_hoist_host W same
  exact ⟨transfer, s, sent, seen s.world.state n⟩

end CoreJS.RetainedCallback

end
