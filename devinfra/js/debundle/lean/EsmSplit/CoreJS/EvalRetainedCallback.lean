module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.RetainedCallback

@[expose] public section

/-! Only the existing recursive host transcripts use this dispatch. Share
the production hoist and the live binding with the machine proofs. -/

namespace CoreJS.RetainedCallback

variable {W : World}

def invoke (fuel slot : Nat) : M W Told :=
  perform (callFn fuel) (construct fuel) hostCode [] (.call (.handle slot) (.prim .undef) [])

private theorem eval_reader {s : State W} {a : Addr} {o : Obj} {closed : Env}
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed [])) (n : Nat) :
    callFn (n + 4) (.obj a) .undef [] s = readVar closed "value" s := by
  rw [callFn_local atObj ordinary code rfl rfl]
  let inner := { closed with this := Val.undef }
  change (((readVar inner "value" >>= fun x => pure (Flow.ret x)) >>= fun flow =>
    match flow with
    | .normal => execStmts (n + 2) inner []
    | other => pure other) >>= Flow.functionResult) s = _
  change _ = readVar inner "value" s
  cases h : readVar inner "value" s <;> simp only [M.bind_apply, h] <;> rfl

private theorem eval_reply {s : State W} {o : Obj} {closed : Env} {b : Bool}
    (held : s.world.handed[0]? = some ⟨2, 0⟩)
    (found : s.objAt ⟨2, 0⟩ = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some ⟨1, 0⟩)
    (live : s.cellAt ⟨1, 0⟩ = some ⟨some (.bool b), true⟩) (n : Nat) :
    invoke (n + 4) 0 s = .ok (.value (.prim (.bool b))) s := by
  have resolve : fromW (.handle 0) s = .ok (.obj ⟨2, 0⟩) s := by simp [fromW, held]
  change ((fromW (.handle 0) >>= fun fn => callFn (n + 4) fn .undef [] >>= fun result =>
    toW result >>= fun out => pure (Told.value out)) s) = _
  have read : readVar closed "value" s = .ok (.bool b) s := by
    simp only [readVar, capture, M.bind_apply, getState, live]
    rfl
  simp only [M.bind_apply, resolve, eval_reader found ordinary code, read]
  rfl

theorem eval_hoist (W : World) :
    ∃ s, register original (initialState W 2 []) = .ok (.handle 0) s ∧
      ∀ (state : W.σ) (n : Nat), let u := withHostState s state
        let t := u.assign ⟨1, 0⟩ (.bool true)
        invoke (n + 4) 0 u = .ok (.value (.prim (.bool false))) u ∧
        writeVar owner "value" (.bool true) u = .ok () t ∧
        invoke (n + 4) 0 t = .ok (.value (.prim (.bool true))) t := by
  obtain ⟨s, o, sent, found, held, ordinary, code, live⟩ := registered_reader W
  refine ⟨s, sent, fun state n => ?_⟩
  let u := withHostState s state
  have seen := across_write (s := u) (writer := owner) (before := .bool false)
    held found ordinary code rfl rfl live (.bool true) n
  exact ⟨eval_reply (s := u) held found ordinary code rfl live n, seen.2.1,
    eval_reply (s := u.assign ⟨1, 0⟩ (.bool true)) held found ordinary code rfl (assigned live (.bool true)) n⟩

end CoreJS.RetainedCallback

end
