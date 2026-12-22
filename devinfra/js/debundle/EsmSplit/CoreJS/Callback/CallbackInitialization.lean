module

public import EsmSplit.CoreJS.RetainedCallback

@[expose] public section

namespace CoreJS.CallbackInitialization

open RetainedCallback

/-- Keep the slot even when the first call throws. -/
def host (propagate : Bool) : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle k] false, _ => (.call (.handle k) (.prim .undef) [], some k)
    | .threw e, st => (if propagate then .throw e else .done (.prim .undef), st)
    | .host "later" _ [] false, some k => (.call (.handle k) (.prim .undef) [], some k)
    | .value v, st => (.done v, st)
    | _, st => (.unknown "unexpected callback step", st)

variable {w : World} {s : State w} {k : Nat} {a cell : Addr} {o : Obj} {closed : Env}

/-- A handed closure can run before its captured declaration. The failed
read propagates the realm-specific throw, including its allocation. -/
theorem early (held : s.world.handed[k]? = some a)
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell)
    (pending : s.cellAt cell = some ⟨none, true⟩) (n : Nat) :
    invokeMachine (n + 7) k s = Error.raiseNative .reference message s := by
  have resolve : fromW (.handle k) s = .ok (.obj a) s := by simp [fromW, held]
  change ((fromW (.handle k) >>= fun fn => Machine.call (n + 7) fn .undef [] >>= fun result =>
    toW result >>= fun out => pure (Told.value out)) s) = _
  simp only [M.bind_apply, resolve, call_reader atObj ordinary code, readVar, capture, getState, pending]
  cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : s.heap[s.region]? <;>
    simp [Error.raiseNative, hp, M.bind_apply, alloc, row, throwErr, throwVal, message] <;> rfl

/-- Stop after hoisting and handing over the function, before the let. -/
def handReader : M w WVal := do
  let env ← hoist original
  toW (← readVar env "read")

private def Ready (r : Res w WVal) : Prop :=
  match r with
  | .ok (.handle 0) t =>
    match t.objAt ⟨2, 0⟩ with
    | some obj =>
      t.world.handed[0]? = some ⟨2, 0⟩ ∧ obj.proxy = none ∧
      obj.code = some (.closure reader ⟨[("value", ⟨1, 0⟩)], .undef, none⟩ []) ∧
      t.cellAt ⟨1, 0⟩ = some ⟨none, true⟩ ∧ t.region = 0
    | none => False
  | _ => False

def Outcome (propagate : Bool) (n : Nat) (r : Res (host propagate) WVal) : Prop :=
    ∃ t : State (host propagate), let saved := withHostState t (some 0)
      let next := saved.assign ⟨1, 0⟩ (.bool false)
      let initial := Told.host "register" (.prim .undef) [.handle 0] false
      r = .ok (.handle 0) t ∧
      t.cellAt ⟨1, 0⟩ = some ⟨none, true⟩ ∧
      invokeMachine (n + 7) 0 saved = .throw (.error .reference message) saved ∧
      (attempt (invokeMachine (n + 7) 0) >>= toldOf) saved =
        .ok (.threw (.error .reference message)) saved ∧
      Machine.converse (n + 8) hostCode [] initial t =
        (if propagate then .throw (.error .reference message) saved else .ok .undef saved) ∧
      (propagate = false → initializeValue owner saved = .ok .normal next ∧
        Machine.converse (n + 8) hostCode [] (.host "later" (.prim .undef) [] false) next = .ok (.bool false) next)

private theorem of_ready {propagate : Bool} {r : Res (host propagate) WVal} (n : Nat) (ready : Ready r) :
    Outcome propagate n r := by
  unfold Outcome
  unfold Ready at ready
  split at ready
  · rename_i t
    split at ready
    · rename_i obj atObj
      obtain ⟨held, ordinary, code, pending, root⟩ := ready
      let saved := withHostState t (some 0)
      let next := saved.assign ⟨1, 0⟩ (.bool false)
      have thrown : invokeMachine (n + 7) 0 saved = .throw (.error .reference message) saved :=
        early (s := saved) (k := 0) (cell := ⟨1, 0⟩) held atObj ordinary code rfl pending n
      have report : (attempt (invokeMachine (n + 7) 0) >>= toldOf) saved =
          .ok (.threw (.error .reference message)) saved := by
        rw [M.attempt_bind_apply, thrown]
        rfl
      refine ⟨t, rfl, pending, thrown, report, ?_, ?_⟩
      · rw [Machine.converse]
        change ((attempt (invokeMachine (n + 7) 0) >>= fun ans =>
          toldOf ans >>= Machine.converse (n + 7) hostCode []) saved) = _
        rw [← bind_assoc, M.bind_apply, report]
        cases propagate <;> rfl
      · intro _
        have live : next.cellAt ⟨1, 0⟩ = some ⟨some (.bool false), true⟩ :=
          assigned (s := saved) (cell := ⟨1, 0⟩) pending (.bool false)
        have read := (across_write (s := next) (before := .bool false) (writer := owner) (slot := 0)
          (cell := ⟨1, 0⟩) held atObj ordinary code rfl rfl live (.bool true) n).1
        constructor
        · rw [initializeValue_eq]
          change Res.ok Flow.normal { next with region := 0 } = .ok .normal next
          rw [← show next.region = 0 from root]
        · rw [Machine.converse]
          change ((attempt (invokeMachine (n + 7) 0) >>= fun ans =>
            toldOf ans >>= Machine.converse (n + 7) hostCode []) next) = _
          simp only [M.bind_apply, attempt, read]
          rfl
    · exact False.elim ready
  · exact False.elim ready

-- Handing over the reader leaves the intrinsic heap untouched.
attribute [local cbv_opaque] builtins

/-- The host may propagate the exact exception or catch it. Only the
caught case resumes the declaration. Later delivery uses the saved slot. -/
theorem registration (propagate : Bool) (n : Nat) :
    Outcome propagate n (handReader (initialState (host propagate) 2 [])) := by
  apply of_ready
  cbv

end CoreJS.CallbackInitialization

end
