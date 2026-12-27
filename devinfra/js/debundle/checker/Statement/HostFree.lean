module

public import CoreJS.Modules.LinkWorld
public import CoreJS.Machine.Basic

public section

/-! What the statement interpreter in `Checker.Footprint` shares with
`Machine.run`: a budget on its own work, the operators whose answer does not
depend on the host, and one step of the machine. -/

namespace Debundle.Checker.HostFree

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine


/-- Nested activations each receive the remaining fuel, so fuel alone does not
bound the work. The counter does; running out only means there is no answer. -/
abbrev Search := StateT Nat Option

def tick : Search Unit := do
  match ← get with
  | 0 => failure
  | n+1 => set n

/-! ## Operations that never consult the host -/

@[expose] def Val.isHost : Val → Bool
  | .host _ => true
  | _ => false

def Ret.isHost : Ret → Bool
  | .val v => Val.isHost v
  | _ => false

section Independent

variable {w : World} {d : Display}

theorem toBoolean_local {v : Val} (h : Val.isHost v = false) (f g : HostIdentity → Option HostObjectIdentity) :
    toBoolean v f = toBoolean v g := by
  cases v <;> first | rfl | (cases h; done)

theorem shortCircuits_local {v : Val} (h : Val.isHost v = false) (op : LogOp)
    (f g : HostIdentity → Option HostObjectIdentity) : shortCircuits op v f = shortCircuits op v g := by
  cases op <;> cases v <;> first | rfl | (cases h; done)

theorem strictEq_local {a b : Val} (ha : Val.isHost a = false) (hb : Val.isHost b = false)
    (f g : HostIdentity → Option HostObjectIdentity) : strictEq a b f = strictEq a b g := by
  cases a <;> cases b <;> first | rfl | (cases ha; done) | (cases hb; done)

theorem looseEq_local {a b : Val} (ha : Val.isHost a = false) (hb : Val.isHost b = false)
    (f g : HostIdentity → Option HostObjectIdentity) : looseEq a b f = looseEq a b g := by
  cases a <;> cases b <;> first | rfl | (cases ha; done) | (cases hb; done)

theorem binop_local {a b : Val} (ha : Val.isHost a = false) (hb : Val.isHost b = false) (op : BinOp)
    (f g : HostIdentity → Option HostObjectIdentity) : binop op a b f = binop op a b g := by
  have same : binopNumeric op a b f = binopNumeric op a b g := by
    cases op <;> simp only [binopNumeric, strictEq_local ha hb f g, looseEq_local ha hb f g]
  unfold binop
  split <;> simp only [same]

end Independent

/-- Local closures that run to completion on their own stack. -/
@[expose] def ordinary (f : Func) : Bool :=
  !(f.kind == .classCtor) && !f.kind.isAsync && f.opaqueBody.isNone

/-- Neither a result nor a throw, which belong to the frame below. -/
@[expose] def evaluates : Control → Bool
  | .ret _ | .raise _ => false
  | _ => true

theorem step_enter {w : World} (h : Hooks w) {c : Control} (ok : evaluates c = true) (k : List Frame) :
    Machine.step h (c, k) = Next.over k <$> guarded (enter h c) := by
  cases c <;> first | rfl | (cases ok; done)

theorem finished_none {w : World} {c : Config}
    (h : (c.stop? (W := World.probe)).isNone) : c.stop? (W := w) = none := by
  obtain ⟨c, k⟩ := c
  unfold Config.stop? at h ⊢
  have finished : (Config.finished? (W := World.probe) (c, k)).isNone →
      Config.finished? (W := w) (c, k) = none := by
    unfold Config.finished?
    split <;> simp_all
  have paused : (Config.pause? (W := World.probe) (c, k)).isNone →
      Config.pause? (W := w) (c, k) = none := by
    unfold Config.pause?
    split <;> simp_all
  cases hf : Config.finished? (W := World.probe) (c, k) with
  | some r => simp [hf] at h
  | none =>
    cases hp : Config.pause? (W := World.probe) (c, k) with
    | some r => simp [hf, hp] at h
    | none => simp [finished (by simp [hf]), paused (by simp [hp])]

theorem run_step {w : World} {c : Config} (h : c.stop? (W := w) = none) (n : Nat) :
    Machine.run (n+1) c = (Machine.step (Machine.hooks w n) c >>= Machine.run n) := by
  rw [Machine.run, h]
  rfl

end Debundle.Checker.HostFree
end
