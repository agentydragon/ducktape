module

public import EsmSplit.CoreJS.ArgumentEnvelope
public import EsmSplit.CoreJS.Request.Frame

@[expose] public section

/-! Reached lexical reads and the heap envelope for passing an alias source by value. -/

namespace CoreJS

/-- Reading a live lexical binding outside the pivot region returns the same
value after replacing the pivot's heap and cell rows. -/
structure ArgumentRead (r : Nat) (s : State W) (env : Env) (x : Name) (v : Val) : Prop where
  live : readVar env x s = .ok v s
  put : ∀ H C, readVar env x (s.put r H C) = .ok v (s.put r H C)

theorem ArgumentRead.of_cell {env : Env} {x : Name} {a : Addr} {s : State W} {r : Nat} {b : Binding} {v : Val}
    (addr : env.vars.lookup x = some a) (outside : a.region ≠ r)
    (cell : s.cellAt a = some b) (value : b.value = some v) : ArgumentRead r s env x v := by
  obtain ⟨val, writable⟩ := b
  cases value
  refine ⟨by simp only [readVar, addr, M.bind_apply, getState, cell]; rfl, fun H C => ?_⟩
  simp only [readVar, addr, M.bind_apply, getState, State.cellAt_put, ite_eq_right outside, cell]
  rfl

theorem ArgumentEnvelope.obj {r source} (a : Addr) (hr : a.region ≠ r) : ArgumentEnvelope r source (.obj a) := by
  simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, hr]

theorem ArgumentEnvelope.cell {r source} (a : Addr) (hr : a.region ≠ r) (ne : a ≠ source) :
    ArgumentEnvelope r source (.cell a) := by simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, hr, ne]

theorem ArgumentEnvelope.away {r source} : Away r (· = source) (ArgumentEnvelope r source) := by
  refine ⟨fun node hn => ?_, fun a ha eq => ?_⟩
  · exact (Bool.and_eq_true_iff.mp hn).1 |> bne_iff_ne.mp
  · subst a
    simp [ArgumentEnvelope, readArgumentAllowed] at ha

end CoreJS

end
