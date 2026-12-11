module

public import EsmSplit.CoreJS.State

@[expose] public section

/-! A run that completes without consulting the world is the same run in every world.

`Replays c g` relates a computation `c` in a base world to the same computation `g` in another world:
whenever `c` completes normally, `g` completes normally from every state with the same program part, with
the same value and again the same program part. A base world that answers nothing (`World.Covers`) makes
each world-dependent primitive either fail in the base world or agree, so a completed base run of a
statement shows that the statement completes in the other world.

Staged for the evaluator-wide induction (`operations/PLAN.md`, milestone 5d). -/

namespace CoreJS

variable {B w : World}

/-- Two states with the same heap, cells, allocation region, output, handed objects and presentation. Only
the world's own state may differ. -/
structure State.SameProgram (s : State B) (t : State w) : Prop where
  heap : t.heap = s.heap
  cells : t.cells = s.cells
  region : t.region = s.region
  out : t.out = s.out
  handed : t.world.handed = s.world.handed
  display : t.display = s.display

theorem State.SameProgram.objAt {s : State B} {t : State w} (same : s.SameProgram t) (a : Addr) :
    t.objAt a = s.objAt a := by
  simp only [State.objAt, same.heap]

/-- Wherever `c` completes normally, `g` completes with the same value and the same program state. -/
def Replays {α : Type} (c : M B α) (g : M w α) : Prop :=
  ∀ s t, s.SameProgram t → ∀ a s', c s = .ok a s' → ∃ t', g t = .ok a t' ∧ s'.SameProgram t'

theorem Replays.pure {α : Type} (a : α) : Replays (pure a : M B α) (pure a : M w α) := by
  intro s t same b s' ran
  cases ran
  exact ⟨t, rfl, same⟩

theorem Replays.bind {α β : Type} {c : M B α} {g : M w α} {f : α → M B β} {h : α → M w β}
    (first : Replays c g) (rest : ∀ a, Replays (f a) (h a)) : Replays (c >>= f) (g >>= h) := by
  intro s t same b s' ran
  simp only [M.bind_apply] at ran ⊢
  cases stepped : c s with
  | ok a mid =>
    rw [stepped] at ran
    obtain ⟨mid', ranG, sameMid⟩ := first s t same a mid stepped
    rw [ranG]
    exact rest a mid mid' sameMid b s' ran
  | throw _ _ => rw [stepped] at ran; cases ran
  | unknown _ _ => rw [stepped] at ran; cases ran
  | fuel => rw [stepped] at ran; cases ran
  | violated _ => rw [stepped] at ran; cases ran

/-- A computation that never completes normally in the base world replays vacuously. This covers every
stop, throw and world request the base world declines. -/
theorem Replays.of_never {α : Type} {c : M B α} (g : M w α) (never : ∀ s a s', c s ≠ .ok a s') :
    Replays c g :=
  fun s _ _ a s' ran => absurd ran (never s a s')

theorem Replays.unknown {α : Type} (why : String) (g : M w α) : Replays (unknown why : M B α) g :=
  .of_never g fun _ _ _ ran => by cases ran

theorem Replays.worldUnknown {α : Type} (why : String) (g : M w α) :
    Replays (worldUnknown why : M B α) g :=
  .of_never g fun _ _ _ ran => by cases ran

theorem Replays.throwVal {α : Type} (v : Val) (g : M w α) : Replays (throwVal v : M B α) g :=
  .of_never g fun _ _ _ ran => by cases ran

theorem Replays.outOfFuel {α : Type} (g : M w α) : Replays (outOfFuel : M B α) g :=
  .of_never g fun _ _ _ ran => by cases ran

theorem Replays.getNonProxyObj (a : Addr) :
    Replays (getNonProxyObj a : M B Obj) (getNonProxyObj a : M w Obj) := by
  intro s t same o s' ran
  obtain ⟨found, plain, rfl⟩ := getNonProxyObj_ok ran
  refine ⟨t, ?_, same⟩
  simp [CoreJS.getNonProxyObj, same.objAt, found, plain]

theorem Replays.alloc (o : Obj) : Replays (alloc o : M B Addr) (alloc o : M w Addr) := by
  intro s t same a s' ran
  simp only [CoreJS.alloc] at ran ⊢
  rw [same.heap, same.region]
  cases region : s.heap[s.region]? with
  | none => rw [region] at ran; cases ran
  | some objs =>
    rw [region] at ran
    cases ran
    exact ⟨_, rfl, ⟨rfl, same.cells, rfl, same.out, same.handed, same.display⟩⟩

theorem Replays.modifyObj (a : Addr) (f : Obj → Obj) :
    Replays (modifyObj a f : M B Unit) (modifyObj a f : M w Unit) := by
  intro s t same x s' ran
  cases ran
  exact ⟨_, rfl, ⟨by simp [same.heap], same.cells, same.region, same.out, same.handed, same.display⟩⟩

/-- The base world refuses at least the writes that `w` refuses: it seals every object `w` seals and
promises absent every root key `w` promises absent. -/
structure World.Covers (B w : World) : Prop where
  sealed : ∀ a, B.sealedBy a = none → w.sealedBy a = none
  absentRootKeys : ∀ slot ∈ w.absentRootKeys, ∃ kept ∈ B.absentRootKeys, kept.1 = slot.1

theorem State.SameProgram.rootWriteViolation (covers : B.Covers w) {s : State B} {t : State w}
    (same : s.SameProgram t) (a : Addr) (f : Obj → Obj) (clear : s.rootWriteViolation a f = none) :
    t.rootWriteViolation a f = none := by
  unfold State.rootWriteViolation at clear ⊢
  split
  next root =>
    subst root
    simp only [↓reduceIte] at clear
    rw [same.objAt]
    cases found : s.objAt objectProto with
    | none => rfl
    | some o =>
      rw [found] at clear
      simp only [Option.bind_some, Option.map_eq_none_iff, List.find?_eq_none] at clear ⊢
      intro slot member hit
      obtain ⟨kept, keptMember, sameKey⟩ := covers.absentRootKeys slot member
      exact clear kept keptMember (by rw [sameKey]; exact hit)
  next => rfl

theorem Replays.writeObj (covers : B.Covers w) (a : Addr) (f : Obj → Obj) :
    Replays (writeObj a f : M B Unit) (writeObj a f : M w Unit) := by
  intro s t same x s' ran
  obtain ⟨unsealed, modified⟩ := writeObj_ok ran
  have rootFree : s.rootWriteViolation a f = none := by
    cases root : s.rootWriteViolation a f with
    | none => rfl
    | some promise => simp [CoreJS.writeObj, unsealed, root, violate] at ran
  obtain ⟨t', ranT, sameT⟩ := Replays.modifyObj (w := w) a (Obj.withWrite f) s t same x s' modified
  refine ⟨t', ?_, sameT⟩
  simp only [CoreJS.writeObj, covers.sealed a unsealed, Option.orElse_none]
  rw [same.rootWriteViolation covers a f rootFree]
  exact ranT

end CoreJS

end
