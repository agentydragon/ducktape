module

public import EsmSplit.CoreJS.Runtime.Host.Interaction

@[expose] public section

namespace CoreJS.CallbackHandle

variable {W : World} {s t : State W} {k j : Nat} {a b : Addr} {o p : Obj}

/-- Keep both the canonical slot used by `toW` and the exact heap object.
For a closure this includes its code and captured environment. -/
def Holds (s : State W) (k : Nat) (a : Addr) (o : Obj) : Prop :=
  s.world.handed.findIdx? (· == a) = some k ∧ s.objAt a = some o

/-- Every allocated object can be handed over, including one previously
handed to this host. No uniqueness assumption on the initial table is needed. -/
theorem handoff (atObj : s.objAt a = some o) :
    ∃ k t, toW (.obj a) s = .ok (.handle k) t ∧ Holds t k a o := by
  simp only [toW]
  split
  · rename_i k found
    exact ⟨k, s, rfl, found, atObj⟩
  · rename_i fresh
    refine ⟨_, _, rfl, ?_, atObj⟩
    simp [Array.findIdx?_push, fresh, Option.or]

theorem Holds.lookup (held : Holds s k a o) : s.world.handed[k]? = some a := by
  obtain ⟨lt, eq, _⟩ := Array.findIdx?_eq_some_iff_getElem.mp held.1
  rw [Array.getElem?_eq_getElem lt, eq_of_beq eq]

/-- A successful host lookup resolves exactly a handed slot. Allocating a
heap object alone cannot make its address available to the host. -/
theorem resolve_iff {v : Val} :
    fromW (.handle k) s = .ok v t ↔ s.world.handed[k]?.map Val.obj = some v ∧ s = t := by
  cases found : s.world.handed[k]? <;> simp [fromW, found]

theorem Holds.resolve (held : Holds s k a o) :
    fromW (.handle k) s = .ok (.obj a) s := by
  simp [fromW, held.lookup]

theorem Holds.resend (held : Holds s k a o) :
    toW (.obj a) s = .ok (.handle k) s := by
  simp [toW, held.1]

/-- A later handoff may append a new slot. It cannot retarget an existing
slot, change its object, or change the handle returned on a repeat handoff. -/
theorem Holds.after_handoff (held : Holds s k a o) {out : WVal}
    (step : toW (.obj b) s = .ok out t) : Holds t k a o := by
  simp only [toW] at step
  split at step <;> cases step
  · exact held
  · exact ⟨by simp [Array.findIdx?_push, held.1, Option.or], held.2⟩

theorem Holds.after_talk (held : Holds s k a o) {msg : Told} {req : Request}
    (step : talk msg s = .ok req t) : Holds t k a o := by
  unfold talk at step
  cases step
  exact ⟨held.1, held.2⟩

/-- Canonical slots track address identity even when two objects have
identical contents. Repeated handoffs of one address reuse its first slot. -/
theorem Holds.sameSlot_iff (first : Holds s k a o) (second : Holds s j b p) :
    k = j ↔ a = b := by
  constructor
  · rintro rfl
    exact Option.some.inj (first.lookup.symm.trans second.lookup)
  · rintro rfl
    exact Option.some.inj (first.1.symm.trans second.1)

theorem Holds.distinct (first : Holds s k a o) (second : Holds s j b p) (different : a ≠ b) :
    k ≠ j := mt (first.sameSlot_iff second).mp different

end CoreJS.CallbackHandle

end
