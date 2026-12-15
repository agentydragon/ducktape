module

public import EsmSplit.CoreJS.HostDispatchClient

@[expose] public section

namespace CoreJS.CallbackInitialization

open RetainedCallback HoistedFunctionLink

def message := "cannot access 'value' before initialization"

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
    invoke (n + 4) k s = Error.raiseNative .reference message s := by
  have resolve : fromW (.handle k) s = .ok (.obj a) s := by simp [fromW, held]
  change ((fromW (.handle k) >>= fun fn => callFn (n + 4) fn .undef [] >>= fun result =>
    toW result >>= fun out => pure (Told.value out)) s) = _
  simp only [M.bind_apply, resolve, call_reader atObj ordinary code, readVar, capture, getState, pending]
  cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : s.heap[s.region]? <;>
    simp [Error.raiseNative, hp, M.bind_apply, alloc, row, throwErr, throwVal, message] <;> rfl

def declaration := Stmt.decl .let_ "value" (.bool false)

/-- Stop after hoisting and handing over the function, before the let. -/
def handReader : M w WVal := do
  let frames ← declareTops [(0, declaration), (1, .funDecl reader)]
  let env := bundleEnv [declaration, .funDecl reader] frames
  initFunctions [original]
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
      invoke (n + 4) 0 saved = .throw (.error .reference message) saved ∧
      RetainedReply 0 (n + 5) initial t
        (if propagate then .error (.error .reference message) else .ok .undef) saved ∧
      (propagate = false → runUnit 2 owner 0 declaration saved = .ok .normal next ∧
        converse (n + 5) hostCode [] (.host "later" (.prim .undef) [] false) next = .ok (.bool false) next)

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
      have thrown : invoke (n + 4) 0 saved = .throw (.error .reference message) saved :=
        early (s := saved) (k := 0) (cell := ⟨1, 0⟩) held atObj ordinary code rfl pending n
      refine ⟨t, rfl, pending, thrown, ?_, ?_⟩
      · unfold invoke at thrown
        refine .call (entered := saved) (receiver := .prim .undef) (args := [])
          (result := .error (.error .reference message)) (next := saved) rfl ?_ rfl ?_
        · simp only [attempt, thrown]
        · cases propagate
          · exact .done rfl rfl
          · exact .threw rfl rfl
      · intro _
        have live : next.cellAt ⟨1, 0⟩ = some ⟨some (.bool false), true⟩ := by
          rw [State.cellAt_assign_self, show saved.cellAt ⟨1, 0⟩ = _ from pending]
          rfl
        have read := (across_write (s := next) (before := .bool false) (writer := owner) (slot := 0)
          (cell := ⟨1, 0⟩) held atObj ordinary code rfl rfl live (.bool true) n).1
        constructor
        · change Res.ok Flow.normal { next with region := 0 } = .ok .normal next
          rw [← show next.region = 0 from root]
        · rw [converse]
          change ((attempt (invoke (n + 4) 0) >>= fun ans =>
            toldOf ans >>= converse (n + 4) hostCode []) next) = _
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
