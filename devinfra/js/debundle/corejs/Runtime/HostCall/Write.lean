module

public import CoreJS.Opaque.CallbackHandle

@[expose] public section

namespace CoreJS

variable {W : World} {s t next : State W} {owner : HostIdentity} {key : String}
  {v : Val} {payload : HostWrite}

/-- The exact payload and state at the setter boundary. Only a heap object
can extend the handed table. Its first slot still names that same object,
and the callability bit comes from its code at the time of the write. -/
inductive HostWrite.Handoff (s : State W) : Val → HostWrite → State W → Prop where
  | prim (p : Primitive) : Handoff s p.val (.prim p) s
  | host (id : HostIdentity) : Handoff s (.host id) (.host id) s
  | obj {a : Addr} {o : Obj} {k : Nat} {sent : State W}
      (found : s.objAt a = some o) (ordinary : o.proxy = none)
      (step : toW (.obj a) s = .ok (.handle k) sent) (info : CallbackHandle.Sent s a k sent) :
      Handoff s (.obj a) (.handle k o.code.isSome) sent

/-- A successful handoff preserves the value, including its object identity.
Decoding still works after the setter changes the world's private state. -/
theorem HostWrite.Handoff.resolve (h : HostWrite.Handoff s v payload t) (state : W.σ) :
    let after := { t with world := { t.world with state } }
    fromW payload.value after = .ok v after := by
  cases h with
  | prim p => rfl
  | host id => rfl
  | obj found _ _ info => simp [HostWrite.value, fromW, (info.holds found).lookup]

theorem setHostProperty_handoff (h : HostWrite.Handoff s v payload t) :
    setHostProperty owner key v s = (writeHostProperty owner key payload >>= fun _ => pure ()) t := by
  cases h with
  | prim p => cases p <;> rfl
  | host id => rfl
  | obj found ordinary step _ =>
    simp only [setHostProperty, M.bind_apply, getNonProxyObj, found, ordinary, Option.isSome_none,
      Bool.false_eq_true, ↓reduceIte, step]
    rfl

private theorem handoff_or_stop (s : State W) (owner : HostIdentity) (key : String) (v : Val) :
    (∃ payload t, HostWrite.Handoff s v payload t) ∨
      ∃ why, setHostProperty owner key v s = .unknown (.model why) s := by
  cases v with
  | undef => exact .inl ⟨_, _, .prim .undef⟩
  | null => exact .inl ⟨_, _, .prim .null⟩
  | bool b => exact .inl ⟨_, _, .prim (.bool b)⟩
  | bigint n => exact .inl ⟨_, _, .prim (.bigint n)⟩
  | num n => exact .inl ⟨_, _, .prim (.num n)⟩
  | str x => exact .inl ⟨_, _, .prim (.str x)⟩
  | host id => exact .inl ⟨_, _, .host id⟩
  | obj a =>
    cases found : s.objAt a with
    | none => right; simp [setHostProperty, M.bind_apply, getNonProxyObj, found]
    | some o =>
      cases proxy : o.proxy with
      | some _ => right; simp [setHostProperty, M.bind_apply, getNonProxyObj, found, proxy, unknown]
      | none =>
        obtain ⟨k, t, ⟨step, info⟩⟩ := CallbackHandle.send s a
        exact .inl ⟨_, _, .obj found proxy step info⟩
  | _ => exact .inr ⟨_, rfl⟩

theorem setHostProperty_missing (h : HostWrite.Handoff s v payload t)
    (missing : W.hostSet owner key payload t.world.state = none) :
    ∃ why, setHostProperty owner key v s = .unknown (.model why) t := by
  obtain ⟨why, stop⟩ := writeHostProperty_missing missing
  exact ⟨why, by rw [setHostProperty_handoff h, M.bind_apply, stop]⟩

/-- Assignment discards only the returned primitive. The private state
and all handles, including any new slot, survive the assignment. -/
theorem setHostProperty_return_iff :
    setHostProperty owner key v s = .ok () next ↔
      ∃ payload t p state, HostWrite.Handoff s v payload t ∧
        W.hostSet owner key payload t.world.state = some (.ret p, state) ∧
        next = { t with world := { t.world with state } } := by
  constructor
  · intro done
    rcases handoff_or_stop s owner key v with ⟨payload, t, h⟩ | ⟨_, stop⟩
    · rw [setHostProperty_handoff h] at done
      obtain ⟨_, _, write, unit⟩ := bind_ok done
      cases unit
      obtain ⟨p, state, reply, _, after⟩ := writeHostProperty_return_iff.mp write
      exact ⟨_, _, p, state, h, reply, after⟩
    · rw [stop] at done; contradiction
  · rintro ⟨payload, t, p, state, h, reply, rfl⟩
    rw [setHostProperty_handoff h, M.bind_apply, writeHostProperty_reply reply]
    rfl

/-- A throw from assignment is precisely a setter throw after a valid
handoff. The assignment propagates its value and state unchanged. -/
theorem setHostProperty_throw_iff {reason : Val} :
    setHostProperty owner key v s = .throw reason next ↔
      ∃ payload t, HostWrite.Handoff s v payload t ∧
        writeHostProperty owner key payload t = .throw reason next := by
  constructor
  · intro thrown
    rcases handoff_or_stop s owner key v with ⟨payload, t, h⟩ | ⟨_, stop⟩
    · refine ⟨_, _, h, ?_⟩
      rw [setHostProperty_handoff h, M.bind_apply] at thrown
      cases write : writeHostProperty owner key payload t <;> rw [write] at thrown <;> cases thrown
      rfl
    · rw [stop] at thrown; contradiction
  · rintro ⟨_, _, h, write⟩
    rw [setHostProperty_handoff h, M.bind_apply, write]

end CoreJS

end
