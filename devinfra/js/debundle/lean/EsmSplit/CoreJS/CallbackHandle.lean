module

public import EsmSplit.CoreJS.Runtime.Host.Interaction

@[expose] public section

namespace CoreJS.CallbackHandle

variable {W : World} {s t : State W} {k j : Nat} {a b : Addr} {o p : Obj}

/-- Keep both the canonical slot used by `toW` and the exact heap object.
For a closure this includes its code and captured environment. -/
def Holds (s : State W) (k : Nat) (a : Addr) (o : Obj) : Prop :=
  s.world.handed.findIdx? (· == a) = some k ∧ s.objAt a = some o

/-- Object conversion can append a slot. It preserves every earlier
canonical slot and all state outside the handle table. The address need
not refer to an allocated object for conversion itself to succeed. -/
structure Sent (s : State W) (a : Addr) (k : Nat) (t : State W) : Prop where
  canonical : t.world.handed.findIdx? (· == a) = some k
  table : t.world.handed = if s.world.handed.findIdx? (· == a) = none then
    s.world.handed.push a else s.world.handed
  frame : t = { s with world := { s.world with handed := t.world.handed } }

/-- Compute the actual slot and successor once. Both executable checks
and dispatch proofs use this witness, including on tables with duplicates. -/
def send (s : State W) (a : Addr) :
    Σ k : Nat, Σ t : State W, PLift (toW (.obj a) s = .ok (.handle k) t ∧ Sent s a k t) := by
  simp only [toW]
  split
  · rename_i k found
    exact ⟨k, s, ⟨rfl, found, by simp [found], rfl⟩⟩
  · rename_i fresh
    refine ⟨s.world.handed.size, _, ⟨rfl, ?_, ?_, rfl⟩⟩
    · simp [Array.findIdx?_push, fresh, Option.or]
    · simp [fresh]

/-- Recover the invariant from an already executed conversion, without
assuming that the supplied slot was the last one in the table. -/
theorem of_sent (sent : toW (.obj a) s = .ok (.handle k) t) : Sent s a k t := by
  obtain ⟨_, _, ⟨actual, info⟩⟩ := send s a
  rw [sent] at actual
  cases actual
  exact info

/-- Appending an address preserves the first slot of every old address. -/
theorem Sent.kept (info : Sent s a k t) (old : s.world.handed.findIdx? (· == b) = some j) :
    t.world.handed.findIdx? (· == b) = some j := by
  rw [info.table]
  split
  · simp [Array.findIdx?_push, old, Option.or]
  · exact old

/-- A host can also use a later alias in an existing table. Even a
noncanonical slot must still resolve after the next handoff. -/
theorem Sent.keptLookup (info : Sent s a k t) (old : s.world.handed[j]? = some b) :
    t.world.handed[j]? = some b := by
  rw [info.table]
  split
  · have bound := (Array.getElem?_eq_some_iff.mp old).1
    simpa [Array.getElem?_push, Nat.ne_of_lt bound, bound] using old
  · exact old

theorem Sent.holds (info : Sent s a k t) (atObj : s.objAt a = some o) : Holds t k a o := by
  refine ⟨info.canonical, ?_⟩
  rw [info.frame]
  exact atObj

/-- Every allocated object can be handed over, including one previously
handed to this host. No uniqueness assumption on the initial table is needed. -/
theorem handoff (atObj : s.objAt a = some o) :
    ∃ k t, toW (.obj a) s = .ok (.handle k) t ∧ Holds t k a o := by
  obtain ⟨k, t, ⟨sent, info⟩⟩ := send s a
  exact ⟨k, t, sent, info.holds atObj⟩

private theorem lookup (found : s.world.handed.findIdx? (· == a) = some k) :
    s.world.handed[k]? = some a := by
  obtain ⟨lt, eq, _⟩ := Array.findIdx?_eq_some_iff_getElem.mp found
  rw [Array.getElem?_eq_getElem lt, eq_of_beq eq]

theorem Holds.lookup (held : Holds s k a o) : s.world.handed[k]? = some a :=
  CallbackHandle.lookup held.1

theorem Sent.resolve (info : Sent s a k t) : fromW (.handle k) t = .ok (.obj a) t := by
  simp [fromW, lookup info.canonical]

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
  obtain ⟨_, _, ⟨actual, info⟩⟩ := send s b
  rw [step] at actual
  cases actual
  refine ⟨info.kept held.1, ?_⟩
  rw [info.frame]
  exact held.2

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
